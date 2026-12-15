// Command music runs the Buzz service.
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
	"strings"
	"syscall"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "music:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 0 {
		if len(args) == 1 && args[0] == "healthcheck" {
			return checkReadiness()
		}
		return errors.New("command-line arguments are not supported; see docs/OPERATIONS.md for configuration")
	}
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

func checkReadiness() error {
	addr := strings.TrimSpace(os.Getenv("MUSIC_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8090"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("invalid MUSIC_ADDR for readiness check")
	}
	switch host {
	case "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Get("http://" + net.JoinHostPort(host, port) + "/readyz")
	if err != nil {
		return fmt.Errorf("readiness check: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("readiness check returned HTTP %d", response.StatusCode)
	}
	return nil
}
