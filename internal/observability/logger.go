// Package observability provides the application logger and HTTP
// instrumentation (structured request logging, request-scoped loggers).
package observability

import (
	"log/slog"
	"os"
	"strings"
)

// Options configures the base logger.
type Options struct {
	Service string // "api" | "worker"
	Env     string // development | staging | production
	Release string // git SHA, or "dev"
	Level   string // debug | info | warn | error
}

// NewLogger builds a JSON slog logger with standard base fields and installs it
// as the slog default. It returns the logger for explicit use as well.
func NewLogger(opts Options) *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLevel(opts.Level),
	})
	logger := slog.New(handler).With(
		slog.String("service", opts.Service),
		slog.String("env", opts.Env),
		slog.String("release", opts.Release),
	)
	slog.SetDefault(logger)
	return logger
}

// parseLevel maps a level string to an slog.Level, defaulting to info.
func parseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
