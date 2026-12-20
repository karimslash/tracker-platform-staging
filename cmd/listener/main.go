package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	// The fleet calendar has to resolve inside the deployed image, which is alpine without
	// the tzdata package. Without this the Asia/Riyadh lookup fails, silently falls back to
	// UTC, and every report cuts its days at the wrong midnight.
	_ "time/tzdata"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/server"
	"github.com/karim/tracker/internal/store"
)

func main() {
	addr := flag.String("addr", ":5000", "TCP address for device connections")
	httpAddr := flag.String("http", ":8080", "HTTP address for health and counters")
	devices := flag.String("devices", "deploy/devices.json", "device registry file")
	dataDir := flag.String("data", "data", "directory for the append-only store")
	healthOnly := flag.Bool("health-only", false, "check the health endpoint and exit (used by the container healthcheck)")
	flag.Parse()

	if *healthOnly {
		url := "http://127.0.0.1" + *httpAddr + "/healthz"
		resp, err := http.Get(url)
		if err != nil {
			os.Exit(1)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		os.Exit(0)
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	reg, err := protocol.LoadRegistry(*devices)
	if err != nil {
		log.Error("cannot load device registry", "err", err)
		os.Exit(1)
	}
	st, err := store.OpenFile(*dataDir, 500)
	if err != nil {
		log.Error("cannot open store", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	srv := server.New(*addr, reg, st, log)
	if err := srv.Listen(); err != nil {
		log.Error("cannot listen", "addr", *addr, "err", err)
		os.Exit(1)
	}
	log.Info("listening", "addr", srv.AddrString(), "devices", reg.Len())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		pos, ev := st.Counts()
		out := map[string]any{
			"ok":           true,
			"positions":    pos,
			"events":       ev,
			"accepted":     srv.Counters.Accepted.Load(),
			"rejected":     srv.Counters.Rejected.Load(),
			"connections":  srv.Counters.Connections.Load(),
			"login_failed": srv.Counters.LoginFailed.Load(),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/recent", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st.Recent(20))
	})
	httpSrv := &http.Server{Addr: *httpAddr, Handler: mux}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("http server", "err", err)
		}
	}()

	if err := srv.Serve(ctx); err != nil {
		log.Error("serve", "err", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	pos, ev := st.Counts()
	log.Info("stopped", "positions", pos, "events", ev)
}
