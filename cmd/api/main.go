// Command api serves the puzzlecafe HTTP API: accounts, daily puzzle results and Topic of the day; it also runs the
// topic job and the morning email.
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

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/httprate"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hridyeshh/puzzlecafe-backend/internal/auth"
	"github.com/hridyeshh/puzzlecafe-backend/internal/config"
	"github.com/hridyeshh/puzzlecafe-backend/internal/db"
	"github.com/hridyeshh/puzzlecafe-backend/internal/devices"
	"github.com/hridyeshh/puzzlecafe-backend/internal/results"
	"github.com/hridyeshh/puzzlecafe-backend/internal/topics"
	"github.com/hridyeshh/puzzlecafe-backend/internal/types"
	"github.com/hridyeshh/puzzlecafe-backend/migrations"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config", "error", err)
		os.Exit(1)
	}
	if len(cfg.GoogleClientIDs) == 0 {
		slog.Warn("Google sign-in refuses every token until GOOGLE_CLIENT_IDS is set")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("create db pool", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		slog.Error("ping postgres", "error", err)
		os.Exit(1)
	}

	// Embedded migrations run on every start, so a deploy converges the schema.
	if err := runMigrations(cfg.DatabaseURL); err != nil {
		slog.Error("run migrations", "error", err)
		os.Exit(1)
	}

	handler, topicsH := routes(cfg, pool)
	go topicsH.Run(ctx)

	srv := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("starting server", "port", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		slog.Error("server error", "error", err)
		os.Exit(1)
	case <-ctx.Done():
		slog.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "error", err)
	}
	slog.Info("server stopped")
}

// routes builds the HTTP handler, and the topics handler whose job main runs. It is separate from main so tests run
// the real router.
func routes(cfg *config.Config, pool *pgxpool.Pool) (http.Handler, *topics.Handler) {
	authH := auth.NewHandler(db.New(pool), cfg)
	resultsH := results.NewHandler(db.New(pool))
	devicesH := devices.NewHandler(db.New(pool))
	topicsH := topics.NewHandler(db.New(pool), cfg, authH)

	r := chi.NewRouter()
	// Two proxies stand in front: Vercel's rewrite sets X-Forwarded-For to the client's address and Railway's edge
	// appends Vercel's, so the client is second from the right (checked against live headers at deploy). A request
	// sent to Railway directly can pick its own address this way, so per-address limits only slow abuse down; the
	// per-email cap on sign-in links is the real limit.
	r.Use(chimiddleware.ClientIPFromXFFTrustedProxies(2))
	r.Use(noQueryInLogs)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(chimiddleware.Timeout(30 * time.Second))
	r.Use(chimiddleware.RequestSize(1 << 20))
	r.Use(limit(300))

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			types.WriteError(w, http.StatusServiceUnavailable, types.ErrCodeInternalServer, "Database unreachable")
			return
		}
		types.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.With(limit(20)).Post("/auth/google", authH.Google) // each call asks Google
		r.With(limit(5)).Post("/auth/email", authH.Email)    // each call may send an email
		r.With(limit(20)).Post("/auth/email/verify", authH.VerifyEmail)
		r.Post("/auth/logout", authH.Logout)

		r.Get("/genres", topicsH.Genres)
		r.Get("/topic", topicsH.Topic)                  // visitors too
		r.With(limit(30)).Post("/notes", topicsH.Notes) // a session, or the morning email's token
		// Visitors too, one a drive. ponytail: anyone can post junk (4 KB, 4 a minute, gone in 90 days); a signed token
		// from the page if it ever floods.
		r.With(limit(4)).Post("/device-report", devicesH.Create)
		r.Get("/email/unsubscribe", topicsH.UnsubscribePage)
		r.Post("/email/unsubscribe", topicsH.Unsubscribe)

		r.Group(func(r chi.Router) {
			r.Use(authH.Authenticate)
			r.Get("/me", authH.Me)
			r.Patch("/me", topicsH.UpdateSettings)
			r.Delete("/me", authH.DeleteMe)
			r.Post("/results", resultsH.Merge)
			r.Get("/stickynotes/connect", topicsH.Connect)
			r.Post("/stickynotes/connect", topicsH.Connected)
			r.Delete("/stickynotes", topicsH.Disconnect)
		})
	})

	// Cross-site writes are refused, by Sec-Fetch-Site or else Origin (Go's CSRF protection). The site's origin is
	// trusted by name: through Vercel's rewrite the Origin is the site while the Host is Railway's.
	csrf := http.NewCrossOriginProtection()
	if err := csrf.AddTrustedOrigin(cfg.SiteURL); err != nil {
		panic(err) // config.Load checked SITE_URL's form
	}
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		types.WriteError(w, http.StatusForbidden, types.ErrCodeForbidden, "Cross-site request refused")
	}))
	return csrf.Handler(r), topicsH
}

// limit allows perMinute requests a minute from each client address.
func limit(perMinute int) func(http.Handler) http.Handler {
	return httprate.Limit(perMinute, time.Minute,
		httprate.WithKeyFuncs(func(r *http.Request) (string, error) { return clientIP(r), nil }),
		httprate.WithLimitHandler(func(w http.ResponseWriter, _ *http.Request) {
			types.WriteError(w, http.StatusTooManyRequests, types.ErrCodeRateLimited, "Too many requests")
		}),
	)
}

// clientIP is the address ClientIPFromXFFTrustedProxies found, or the connection's own when there was no proxy header
// to read (local runs).
func clientIP(r *http.Request) string {
	if ip := chimiddleware.GetClientIP(r.Context()); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// runMigrations applies pending up migrations from the embedded SQL files.
// It is a no-op when the schema is already current.
func runMigrations(databaseURL string) error {
	src, err := iofs.New(migrations.Files, ".")
	if err != nil {
		return fmt.Errorf("open migration source: %w", err)
	}
	defer src.Close()

	// golang-migrate picks its driver by URL scheme; pgx/v5 registers as "pgx5".
	migrateURL := databaseURL
	for _, prefix := range []string{"postgresql://", "postgres://"} {
		if strings.HasPrefix(migrateURL, prefix) {
			migrateURL = "pgx5://" + strings.TrimPrefix(migrateURL, prefix)
			break
		}
	}

	m, err := migrate.NewWithSourceInstance("iofs", src, migrateURL)
	if err != nil {
		return fmt.Errorf("init migrate: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// noQueryInLogs keeps query strings out of chi's Logger, which prints r.RequestURI: some carry tokens or personal
// data (the morning email's unsubscribe ?t=). Handlers read r.URL, which keeps them.
func noQueryInLogs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(r.Context()) // a copy: the caller's request stays as it was
		r.RequestURI = r.URL.EscapedPath()
		next.ServeHTTP(w, r)
	})
}
