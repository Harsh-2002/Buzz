// Package server owns the same-origin HTTP surface: root health routes, the
// optional /api/v1 handler, and an optional embedded UI fallback.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// Upstream is the readiness dependency. The Jellyfin client implements it.
type Upstream interface {
	Ping(context.Context) error
}

// Options configures the HTTP handler.
type Database interface {
	Ping(context.Context) error
}

type Options struct {
	DataDir          string
	Upstream         Upstream
	Database         Database
	APIHandler       http.Handler
	UIHandler        http.Handler
	RadioHandler     http.Handler
	RadioPublic      bool
	ReadinessTimeout time.Duration
}

// Server is the app's root HTTP handler.
type Server struct {
	dataDir          string
	upstream         Upstream
	database         Database
	readinessTimeout time.Duration
	handler          http.Handler
}

// New creates the handler and verifies the data directory is usable.
func New(opts Options) (*Server, error) {
	if opts.DataDir == "" {
		return nil, errors.New("data directory is required")
	}
	if err := ensureDataDir(opts.DataDir); err != nil {
		return nil, err
	}
	if opts.ReadinessTimeout <= 0 {
		opts.ReadinessTimeout = 3 * time.Second
	}
	s := &Server{
		dataDir:          opts.DataDir,
		upstream:         opts.Upstream,
		database:         opts.Database,
		readinessTimeout: opts.ReadinessTimeout,
	}
	mux := http.NewServeMux()
	if opts.APIHandler != nil {
		mux.Handle("/api/v1/", opts.APIHandler)
	}
	// Always reserve the station namespace so disabled or unknown station
	// requests cannot fall through to the Music API or the SPA shell.
	radio := opts.RadioHandler
	if radio == nil {
		radio = http.HandlerFunc(notFound)
	}
	mux.Handle("/api/v1/radio", radio)
	mux.Handle("/api/v1/radio/", radio)
	mux.Handle("/radio/live", radio)
	mux.Handle("/radio/live/", radio)
	mux.HandleFunc("GET /api/v1/radio/availability", func(w http.ResponseWriter, _ *http.Request) {
		enabled := opts.RadioHandler != nil
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": enabled, "public": enabled && opts.RadioPublic})
	})
	// Unknown API and trailing health paths must never fall through to the
	// SPA shell. More specific /api/v1/ routes still win over these guards.
	mux.HandleFunc("/api", notFound)
	mux.HandleFunc("/api/", notFound)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	if opts.UIHandler != nil {
		ui := opts.UIHandler
		mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if reservedPath(r.URL.Path) {
				notFound(w, r)
				return
			}
			ui.ServeHTTP(w, r)
		}))
	}
	s.handler = securityHeaders(mux)
	return s, nil
}

// Handler returns the same-origin handler.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNotFound)
}

func reservedPath(value string) bool {
	return value == "/api" || strings.HasPrefix(value, "/api/") ||
		value == "/radio/live" || strings.HasPrefix(value, "/radio/live/") ||
		value == "/healthz" || strings.HasPrefix(value, "/healthz/") ||
		value == "/readyz" || strings.HasPrefix(value, "/readyz/")
}

type readyResponse struct {
	Status string      `json:"status"`
	Checks readyChecks `json:"checks"`
}

type readyChecks struct {
	Database string `json:"database"`
	Jellyfin string `json:"jellyfin"`
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	checks := readyChecks{Database: "ok", Jellyfin: "unreachable"}
	if s.database != nil {
		ctx, cancel := context.WithTimeout(r.Context(), s.readinessTimeout)
		err := s.database.Ping(ctx)
		cancel()
		if err != nil {
			checks.Database = "unavailable"
		}
	} else if err := probeDataDir(s.dataDir); err != nil {
		checks.Database = "unavailable"
	}
	if s.upstream != nil {
		ctx, cancel := context.WithTimeout(r.Context(), s.readinessTimeout)
		err := s.upstream.Ping(ctx)
		cancel()
		if err == nil {
			checks.Jellyfin = "ok"
		}
	}
	status := "ok"
	code := http.StatusOK
	if checks.Database != "ok" || checks.Jellyfin != "ok" {
		status = "degraded"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, readyResponse{Status: status, Checks: checks})
}

func ensureDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("stat data directory: %w", err)
	}
	if !info.IsDir() {
		return errors.New("data directory is not a directory")
	}
	return probeDataDir(dir)
}

func probeDataDir(dir string) error {
	f, err := os.CreateTemp(dir, ".ready-*")
	if err != nil {
		return err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Remove(name)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
