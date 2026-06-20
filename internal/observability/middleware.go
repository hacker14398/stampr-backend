package observability

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

type ctxKey int

const loggerKey ctxKey = iota

// LoggerFrom returns the request-scoped logger stored in ctx, or the slog
// default if none is present. Handlers use this so their log lines carry the
// request_id automatically.
func LoggerFrom(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// RequestLogger returns middleware that:
//   - derives a request-scoped logger carrying request_id and injects it into
//     the request context (retrievable via LoggerFrom), and
//   - emits exactly one structured log line per request on completion.
//
// Paths listed in skip are served without an access-log line (e.g. health
// probes), but still get a request-scoped logger. It expects chi's RequestID
// middleware to run before it.
func RequestLogger(base *slog.Logger, skip ...string) func(http.Handler) http.Handler {
	skipSet := make(map[string]struct{}, len(skip))
	for _, p := range skip {
		skipSet[p] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := middleware.GetReqID(r.Context())
			w.Header().Set("X-Request-Id", reqID) // chi's RequestID doesn't echo it

			reqLogger := base.With(slog.String("request_id", reqID))
			r = r.WithContext(context.WithValue(r.Context(), loggerKey, reqLogger))

			if _, skipped := skipSet[r.URL.Path]; skipped {
				next.ServeHTTP(w, r)
				return
			}

			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			start := time.Now()
			next.ServeHTTP(ww, r)

			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}

			reqLogger.LogAttrs(r.Context(), slog.LevelInfo, "http request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int("bytes", ww.BytesWritten()),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("ip", r.RemoteAddr),
			)
		})
	}
}
