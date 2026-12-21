package observability

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type ctxKey int

const (
	loggerKey ctxKey = iota
	errorKey
)

// errorSlot carries the error behind a response from the handler that wrote
// it back up to RequestLogger, so a 5xx is logged with its cause (H8).
type errorSlot struct{ err error }

// RecordError notes err as the cause of the current response. Handlers call it
// through handlers.WriteError; it is a no-op outside RequestLogger.
func RecordError(ctx context.Context, err error) {
	if slot, ok := ctx.Value(errorKey).(*errorSlot); ok && err != nil {
		slot.err = err
	}
}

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
//   - emits exactly one structured log line per request on completion, with
//     the chi route pattern. A response with status >= 500 is logged at error
//     level with the error recorded via RecordError and its cause (H8).
//
// Paths listed in skip (health probes) get no access-log line unless they
// fail with a 5xx. It expects the request-ID middleware to run before it.
func RequestLogger(base *slog.Logger, skip ...string) func(http.Handler) http.Handler {
	skipSet := make(map[string]struct{}, len(skip))
	for _, p := range skip {
		skipSet[p] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := middleware.GetReqID(r.Context())
			w.Header().Set("X-Request-Id", reqID)

			reqLogger := base.With(slog.String("request_id", reqID))
			slot := &errorSlot{}
			ctx := context.WithValue(r.Context(), loggerKey, reqLogger)
			ctx = context.WithValue(ctx, errorKey, slot)
			r = r.WithContext(ctx)

			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			start := time.Now()
			next.ServeHTTP(ww, r)

			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			if _, skipped := skipSet[r.URL.Path]; skipped && status < http.StatusInternalServerError {
				return
			}

			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("route", routePattern(r)),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int("bytes", ww.BytesWritten()),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("ip", r.RemoteAddr),
			}
			level := slog.LevelInfo
			if status >= http.StatusInternalServerError {
				level = slog.LevelError
				attrs = append(attrs, errorAttrs(slot.err)...)
			}
			reqLogger.LogAttrs(r.Context(), level, "http request", attrs...)
		})
	}
}

// routePattern returns the matched chi route (e.g. /api/v1/bookings/{id}),
// or "" when no route matched.
func routePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		return rctx.RoutePattern()
	}
	return ""
}

// errorAttrs describes the recorded error: its message, the wrapped cause
// (for an apierr.Error the message is generic and the cause is the real
// failure) and the API error code when there is one.
func errorAttrs(err error) []slog.Attr {
	if err == nil {
		return []slog.Attr{slog.String("error", "unrecorded (status written without handlers.WriteError)")}
	}
	attrs := []slog.Attr{slog.String("error", err.Error())}
	if cause := errors.Unwrap(err); cause != nil {
		attrs = append(attrs, slog.String("cause", cause.Error()))
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		attrs = append(attrs, slog.String("error_code", coded.ErrorCode()))
	}
	return attrs
}
