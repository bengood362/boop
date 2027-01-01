// Command boop runs the Boop notification server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/chrisgreg/boop/server/internal/api"
	"github.com/chrisgreg/boop/server/internal/apns"
	"github.com/chrisgreg/boop/server/internal/auth"
	"github.com/chrisgreg/boop/server/internal/config"
	"github.com/chrisgreg/boop/server/internal/database"
	"github.com/chrisgreg/boop/server/internal/delivery"
	"github.com/chrisgreg/boop/server/internal/devices"
	"github.com/chrisgreg/boop/server/internal/events"
	"github.com/chrisgreg/boop/server/internal/pairing"
	"github.com/chrisgreg/boop/server/internal/projects"
	"github.com/chrisgreg/boop/server/internal/settings"
	"github.com/chrisgreg/boop/server/internal/silences"
	"github.com/chrisgreg/boop/server/internal/web"
	"github.com/chrisgreg/boop/server/internal/webpush"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "boop:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open database %s: %w", cfg.DatabasePath, err)
	}
	defer db.Close()

	st := settings.New(db)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Retention: an explicit BOOP_RETENTION_DAYS wins; otherwise the UI-saved value (default 90) is kept.
	if cfg.RetentionDaysSet {
		err = st.Set(ctx, settings.KeyRetentionDays, strconv.Itoa(cfg.RetentionDays))
	} else {
		err = st.SetDefault(ctx, settings.KeyRetentionDays, strconv.Itoa(cfg.RetentionDays))
	}
	if err != nil {
		return err
	}

	devStore := devices.New(db)
	webPushStore := webpush.NewStore(db)
	webPushClient, err := webpush.NewClient(ctx, webPushStore, cfg.WebPushContact)
	if err != nil {
		return fmt.Errorf("initialize Web Push: %w", err)
	}
	log.Info("web_push.configured")
	client, apnsErr := setupAPNS(cfg.APNS, log)
	var sender delivery.Sender // stays a nil interface without a client
	if client != nil {
		sender = client
	}
	dispatcher := delivery.New(db, devStore, sender, webPushStore, webPushClient, log)

	admin, err := auth.NewAdmin(ctx, db, log, cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		return err
	}
	if admin.Enabled() {
		log.Info("auth.enabled", "user", cfg.AdminUser)
	} else {
		log.Warn("auth.disabled", "hint", "set BOOP_ADMIN_USER and BOOP_ADMIN_PASSWORD to protect the web UI")
	}

	evStore := events.New(db)
	srv := &api.Server{
		Config: cfg, DB: db, Log: log, Settings: st,
		Projects: projects.New(db), Devices: devStore, Pairing: pairing.New(db, devStore), Events: evStore, Silences: silences.New(db),
		WebPush: webPushStore, WebPushClient: webPushClient,
		Dispatcher: dispatcher, APNS: client, APNSError: apnsErr, Admin: admin, StartedAt: time.Now(), Web: web.Handler(),
	}

	if err := srv.RecoverPushes(ctx); err != nil {
		return fmt.Errorf("recover pending pushes: %w", err)
	}
	dispatcher.Start(ctx)

	go retentionLoop(ctx, log, st, evStore, srv.Pairing, admin, cfg.RetentionDays)

	httpServer := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.ListenAndServe() }()
	log.Info("server.started", "host", cfg.Host, "port", cfg.Port, "database", cfg.DatabasePath, "version", api.Version)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	log.Info("server.stopping")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	stop()
	dispatcher.Wait()
	return nil
}

// setupAPNS returns the client for the optional native iOS app, or nil and the
// reason there is none. Leaving APNs unset is normal: Web Push does not use it.
// Setting only part of it is a mistake worth a warning.
func setupAPNS(cfg config.APNS, log *slog.Logger) (*apns.Client, string) {
	if !cfg.Configured() {
		if cfg.Unset() {
			log.Debug("apns.not_configured", "hint", "optional; only the native iOS app uses it")
		} else {
			log.Warn("apns.not_configured", "missing", cfg.Missing())
		}
		return nil, "missing " + join(cfg.Missing())
	}
	client, err := apns.New(cfg)
	if err != nil {
		log.Warn("apns.invalid", "error", err.Error())
		return nil, err.Error()
	}
	log.Info("apns.configured", "environment", cfg.Environment, "bundle_id", cfg.BundleID)
	return client, ""
}

// retentionLoop prunes old events and expired logins once at start and then hourly.
func retentionLoop(ctx context.Context, log *slog.Logger, st *settings.Store, ev *events.Store, pr *pairing.Store, admin *auth.Admin, def int) {
	run := func() {
		if err := admin.Cleanup(ctx); err != nil {
			log.Error("auth.cleanup_failed", "error", err.Error())
		}
		days, err := st.GetInt(ctx, settings.KeyRetentionDays, def)
		if err != nil {
			log.Error("retention.failed", "error", err.Error())
			return
		}
		n, err := ev.Prune(ctx, days, time.Now())
		if err != nil {
			log.Error("retention.failed", "error", err.Error())
			return
		}
		_ = pr.Cleanup(ctx)
		if n > 0 {
			log.Info("retention.completed", "deleted", n, "retention_days", days)
		}
	}
	run()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	switch level {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func join(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
