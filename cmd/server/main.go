// Command server is the public HTTP face: it receives device reports over HTTPS, stores
// them, and shows enough state to prove a report arrived. It is the degree-B deployment
// target (free HTTPS hosting) and the degree-C one (a server with a real TCP port runs
// this and the listener side by side).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/karim/tracker/internal/ingest"
	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	started := time.Now()
	port := env("PORT", "8080")
	devicesPath := env("DEVICES", "deploy/devices.json")
	dsn := os.Getenv("DATABASE_URL")
	token := os.Getenv("API_TOKEN")

	reg, err := protocol.LoadRegistry(devicesPath)
	if err != nil {
		log.Error("cannot load device registry", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var st store.Store
	if dsn != "" {
		st, err = store.OpenPostgres(ctx, dsn)
		if err != nil {
			log.Error("cannot open postgres", "err", err)
			os.Exit(1)
		}
		log.Info("store ready", "backend", "postgres")
	} else {
		st, err = store.OpenFile(env("DATA", "data"), 500)
		if err != nil {
			log.Error("cannot open store", "err", err)
			os.Exit(1)
		}
		log.Warn("store ready", "backend", "file", "note", "DATABASE_URL is not set, data is on local disk")
	}
	defer st.Close()

	if token == "" {
		log.Warn("API_TOKEN is not set: read endpoints are closed")
	}

	maxAgeDays, _ := strconv.Atoi(env("INGEST_MAX_AGE_DAYS", "30"))
	api := &ingest.Server{Reg: reg, Store: st, Log: log, Token: token,
		MaxAge: time.Duration(maxAgeDays) * 24 * time.Hour}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("http listening", "port", port, "devices", reg.Len())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown", "err", err)
	}
	pos, ev := st.Counts()
	log.Info("stopped", "positions", pos, "events", ev, "uptime", time.Since(started).Round(time.Second).String())
}
