// Command server is the public HTTP face: it receives device reports over HTTPS, stores
// them, and shows enough state to prove a report arrived. It is the degree-B deployment
// target (free HTTPS hosting) and the degree-C one (a server with a real TCP port runs
// this and the listener side by side).
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/demo"
	"github.com/karim/tracker/internal/ingest"
	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
	"github.com/karim/tracker/internal/trip"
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

	// Storage is attached in the background. The process listens immediately, because a
	// container that waits for a sleeping database before opening its port is reported as
	// down and ends up in a restart loop; a sleeping Neon is exactly that case.
	lazy := store.NewLazy()
	st := store.Store(lazy)

	// The demo writer is off unless DEMO_INGEST is explicitly on, and even then it can only
	// write for devices marked demo in the registry - it refuses anything else by name.
	if demo.Enabled(os.Getenv("DEMO_INGEST")) {
		if devices, derr := demo.DevicesFrom(reg.All()); derr != nil {
			log.Error("demo ingest refused", "err", derr)
		} else if len(devices) > 0 {
			writer := &demo.Writer{Store: st, Log: log, Devices: devices}
			go writer.Run(ctx)
			log.Warn("DEMO_INGEST is on: synthetic positions for demo devices only", "devices", len(devices))
		}
	}
	// People and sessions live in the database once it answers. Until then the handle says
	// "not ready" instead of pretending a password is wrong.
	accounts := auth.NewLazy()

	go func() {
		backoff := 2 * time.Second
		for attempt := 1; ; attempt++ {
			var inner store.Store
			var err error
			if dsn != "" {
				var db *sql.DB
				db, err = store.Connect(ctx, dsn)
				if err == nil {
					inner = store.NewPostgres(db)
					// The staging accounts move into the database on the first boot after
					// this change, and are never imported again.
					if users, serr := auth.SeedUsers(); serr == nil {
						if n, serr := auth.SeedUsersInto(ctx, db, users); serr != nil {
							log.Error("cannot import the staging accounts", "err", serr)
						} else if n > 0 {
							log.Warn("imported the staging accounts into the database", "users", n)
						}
					}
					accounts.Set(auth.OpenPostgresStore(db))
				}
			} else {
				inner, err = store.OpenFile(env("DATA", "data"), 500)
			}
			if err == nil {
				lazy.Set(inner)
				backend := "postgres"
				if dsn == "" {
					backend = "file"
				}
				log.Info("store ready", "backend", backend, "attempt", attempt)
				return
			}
			log.Warn("store not ready, retrying", "attempt", attempt, "in", backoff.String(), "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}()
	defer lazy.Close()

	if token == "" {
		log.Warn("API_TOKEN is not set: read endpoints are closed")
	}

	maxAgeDays, _ := strconv.Atoi(env("INGEST_MAX_AGE_DAYS", "30"))
	api := &ingest.Server{Reg: reg, Store: st, Log: log, Token: token, Auth: accounts,
		MaxAge:   time.Duration(maxAgeDays) * 24 * time.Hour,
		Ready:    func() bool { ok, _ := lazy.Ready(); return ok },
		GapAfter: trip.DefaultGapAfter}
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
