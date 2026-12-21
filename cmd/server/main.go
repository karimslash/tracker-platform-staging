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
	"sync"
	"syscall"
	"time"

	"github.com/karim/tracker/internal/alert"
	"github.com/karim/tracker/internal/auth"
	"github.com/karim/tracker/internal/demo"
	"github.com/karim/tracker/internal/fleettz"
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

	// Zones and alerts are filled in once the database is connected, further down. They stay
	// nil without one, and the screens then say the feature is unavailable instead of failing
	// at the first request.
	zoneStore := alert.NewLazy()

	// The demo writer is off unless DEMO_INGEST is explicitly on, and even then it can only
	// write for devices marked demo in the registry - it refuses anything else by name. It is
	// started only once the registry has been filled from the database, because a writer
	// started against an empty registry would have nothing to write and would say nothing.
	// The API server is built further down, but the demo writer starts above it. The mutex is
	// the seam: the writer asks for the server at each tick, and the server is published once it
	// exists. A nil read means "not yet", which costs one demo tick and no correctness.
	var apiMu sync.Mutex
	var api *ingest.Server

	startDemo := func() {
		if !demo.Enabled(os.Getenv("DEMO_INGEST")) {
			return
		}
		devices, derr := demo.DevicesFrom(reg.All())
		if derr != nil {
			log.Error("demo ingest refused", "err", derr)
			return
		}
		if len(devices) == 0 {
			log.Warn("DEMO_INGEST is on but the registry holds no demo devices")
			return
		}
		writer := &demo.Writer{Store: st, Log: log, Devices: devices,
			Observe: func(ctx context.Context, d protocol.Device, p protocol.Position) {
				apiMu.Lock()
				server := api
				apiMu.Unlock()
				if server != nil {
					server.ObservePosition(ctx, d, p)
				}
			}}
		go writer.Run(ctx)
		log.Warn("DEMO_INGEST is on: synthetic positions for demo devices only", "devices", len(devices))
	}
	if dsn == "" {
		// Without a database the file is the record, and it is already loaded.
		startDemo()
	}
	// People and sessions live in the database once it answers. Until then the handle says
	// "not ready" instead of pretending a password is wrong.
	accounts := auth.NewLazy()
	devices := store.NewLazyRegistry()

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
					// Zones and alerts need rows, so they exist only when there is a database.
					// Without one the screens say so rather than pretending to save.
					zoneStore.Set(alert.OpenPG(db))
					devices.Set(store.NewDeviceRegistry(db))
					// The registry file is imported once, then the database is the record.
					if fileDevices := reg.All(); len(fileDevices) > 0 {
						if n, derr := store.SeedDevicesInto(ctx, db, fileDevices); derr != nil {
							log.Error("cannot import the device registry", "err", derr)
						} else if n > 0 {
							log.Warn("imported the device registry into the database", "devices", n)
						}
					}
					if devices, derr := store.LoadDevices(ctx, db); derr != nil {
						log.Error("cannot read the device registry", "err", derr)
					} else if len(devices) > 0 {
						reg.Reset(devices)
						log.Info("device registry loaded", "devices", len(devices))
						startDemo()
					}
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

	// The fleet's calendar. Reports cut days at local midnight, and a day that starts at UTC
	// midnight is the wrong day for the person reading it.
	loc := fleettz.Load(env("FLEET_TZ", fleettz.Default), log)

	maxAgeDays, _ := strconv.Atoi(env("INGEST_MAX_AGE_DAYS", "30"))
	server := &ingest.Server{Reg: reg, Store: st, Log: log, Token: token, Auth: accounts, Devices: devices,
		Zones: zoneStore, Engine: alert.NewEngine(),
		MaxAge:   time.Duration(maxAgeDays) * 24 * time.Hour,
		Ready:    func() bool { ok, _ := lazy.Ready(); return ok },
		GapAfter: trip.DefaultGapAfter,
		Loc:      loc}
	apiMu.Lock()
	api = server
	apiMu.Unlock()
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           server.Handler(),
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
