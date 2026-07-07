package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/itachi47/stampr-backend/internal/cache"
	"github.com/itachi47/stampr-backend/internal/config"
	"github.com/itachi47/stampr-backend/internal/db"
	"github.com/itachi47/stampr-backend/internal/observability"
	"github.com/itachi47/stampr-backend/internal/server"
	"github.com/itachi47/stampr-backend/internal/wiring"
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
		logger.Error("database connection failed", "err", err)
		os.Exit(1)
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
		logger.Error("redis connection failed", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()

	sessions := wiring.UserSessionStore(cfg, rdb)

	auth, err := wiring.AuthHandler(cfg, logger, pool, rdb, sessions)
	if err != nil {
		logger.Error("auth wiring failed", "err", err)
		os.Exit(1)
	}

	me, err := wiring.MeHandler(cfg, logger, pool)
	if err != nil {
		logger.Error("me wiring failed", "err", err)
		os.Exit(1)
	}

	applicants, err := wiring.ApplicantsHandler(cfg, pool)
	if err != nil {
		logger.Error("applicants wiring failed", "err", err)
		os.Exit(1)
	}

	catalogue, err := wiring.CatalogueHandler(cfg, pool)
	if err != nil {
		logger.Error("catalogue wiring failed", "err", err)
		os.Exit(1)
	}

	bookings, err := wiring.BookingsHandler(cfg, pool)
	if err != nil {
		logger.Error("bookings wiring failed", "err", err)
		os.Exit(1)
	}

	payments, err := wiring.PaymentsHandler(cfg, pool, logger)
	if err != nil {
		logger.Error("payments wiring failed", "err", err)
		os.Exit(1)
	}

	documents, err := wiring.DocumentsHandler(cfg, pool, logger)
	if err != nil {
		logger.Error("documents wiring failed", "err", err)
		os.Exit(1)
	}

	applicantDocs, err := wiring.ApplicantDocsHandler(cfg, pool, logger)
	if err != nil {
		logger.Error("applicant documents wiring failed", "err", err)
		os.Exit(1)
	}

	srv := server.New(cfg, logger, pool, rdb, sessions, auth, me, applicants, catalogue, bookings, payments, documents, applicantDocs)

	logger.Info("starting API server", "port", cfg.Port)
	if err := srv.Run(ctx); err != nil {
		logger.Error("server error", "err", err)
		os.Exit(1)
	}
	logger.Info("server stopped cleanly")
}
