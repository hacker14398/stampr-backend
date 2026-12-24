package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hacker14398/stampr-backend/internal/async"
	"github.com/hacker14398/stampr-backend/internal/cache"
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/db"
	"github.com/hacker14398/stampr-backend/internal/observability"
	"github.com/hacker14398/stampr-backend/internal/server"
	"github.com/hacker14398/stampr-backend/internal/wiring"
)

// release is the build identifier, overridable at build time via
// -ldflags "-X main.release=<git-sha>".
var release = "dev"

func main() {
	cfg, err := config.Load()
	if err != nil {
		// Logger isn't configured yet; the slog default is fine for a fatal.
		slog.Error("config error", "err", err)
		os.Exit(1)
	}

	logger := observability.NewLogger(observability.Options{
		Service: "api",
		Env:     cfg.Env,
		Release: release,
		Level:   cfg.LogLevel,
	})

	// run owns every deferred close, so they all run before the exit below.
	if err := run(cfg, logger); err != nil {
		logger.Error("api exited with error", "err", err)
		os.Exit(1)
	}
	logger.Info("server stopped cleanly")
}

func run(cfg *config.Config, logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, db.Config{
		DSN:               cfg.DatabaseURL,
		AppName:           "stampr-api",
		MaxConns:          cfg.DBMaxConns,
		MinConns:          cfg.DBMinConns,
		MaxConnLifetime:   cfg.DBMaxConnLifetime,
		MaxConnIdleTime:   cfg.DBMaxConnIdleTime,
		HealthCheckPeriod: cfg.DBHealthCheckPeriod,
		ConnectTimeout:    cfg.DBConnectTimeout,
	})
	if err != nil {
		return fmt.Errorf("database connection: %w", err)
	}
	defer pool.Close()

	rdb, err := cache.Connect(ctx, cache.Config{
		URL:            cfg.RedisURL,
		PoolSize:       cfg.RedisPoolSize,
		MinIdleConns:   cfg.RedisMinIdleConns,
		DialTimeout:    cfg.RedisDialTimeout,
		ReadTimeout:    cfg.RedisReadTimeout,
		WriteTimeout:   cfg.RedisWriteTimeout,
		ConnectTimeout: cfg.RedisConnectTimeout,
	})
	if err != nil {
		return fmt.Errorf("redis connection: %w", err)
	}
	defer func() { _ = rdb.Close() }()

	// Web logins use the session cookie, mobile logins bearer tokens; the
	// session middleware accepts both and puts the same account context on
	// the request.
	tokens := wiring.BearerTokenStore(rdb)
	sessions := wiring.UserSessionStore(cfg, rdb, tokens)

	// Post-response work (password-reset mail, OTP resend) runs here until the
	// worker lands; drained on shutdown below.
	background := async.NewRunner()

	auth, err := wiring.AuthHandler(cfg, logger, pool, rdb, sessions, tokens, background)
	if err != nil {
		return fmt.Errorf("auth wiring: %w", err)
	}
	me, err := wiring.MeHandler(cfg, logger, pool)
	if err != nil {
		return fmt.Errorf("me wiring: %w", err)
	}
	applicants, err := wiring.ApplicantsHandler(cfg, pool)
	if err != nil {
		return fmt.Errorf("applicants wiring: %w", err)
	}
	catalogue, err := wiring.CatalogueHandler(cfg, pool)
	if err != nil {
		return fmt.Errorf("catalogue wiring: %w", err)
	}
	bookings, err := wiring.BookingsHandler(cfg, pool)
	if err != nil {
		return fmt.Errorf("bookings wiring: %w", err)
	}
	payments, err := wiring.PaymentsHandler(cfg, pool, logger)
	if err != nil {
		return fmt.Errorf("payments wiring: %w", err)
	}
	documents, err := wiring.DocumentsHandler(cfg, pool, logger)
	if err != nil {
		return fmt.Errorf("documents wiring: %w", err)
	}
	applicantDocs, err := wiring.ApplicantDocsHandler(cfg, pool, logger)
	if err != nil {
		return fmt.Errorf("applicant documents wiring: %w", err)
	}

	srv := server.New(cfg, logger, pool, rdb, sessions, auth, me, applicants, catalogue, bookings, payments, documents, applicantDocs)

	logger.Info("starting API server", "port", cfg.Port)
	runErr := srv.Run(ctx)

	drainCtx, cancelDrain := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelDrain()
	if err := background.Wait(drainCtx); err != nil {
		logger.Warn("background tasks did not finish before shutdown", "err", err)
	}
	if runErr != nil {
		return fmt.Errorf("server: %w", runErr)
	}
	return nil
}
