// Command music runs the Phase 0 service scaffold.
//
// Phase 0 exposes only root liveness and readiness checks. It never starts a
// fixture upstream unless MUSIC_FIXTURES is explicitly enabled, and it never
// contacts a Jellyfin server named by a browser.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "music:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	if len(cfg.Ignored) > 0 {
		// An old launch script keeps working: removed and unknown variables are
		// ignored, never a failure. Only names are logged, never values.
		logger.Info("ignoring configuration that is no longer used", "variables", strings.Join(cfg.Ignored, ","))
	}
	for _, warning := range cfg.Warnings() {
		logger.Warn(warning)
	}

	service, err := app.New(cfg)
	if err != nil {
		return err
	}
	defer service.Close()
	if service.FixtureActive() {
		logger.Info("fixture upstream enabled")
	} else if cfg.JellyfinURL == "" {
		logger.Warn("no Jellyfin upstream configured; readiness will be degraded")
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           service.Handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		service.StopRadio()
		service.StopPartyRooms()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown HTTP server: %w", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
