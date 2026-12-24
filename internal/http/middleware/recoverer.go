package middleware

import (
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/observability"
)

// Recoverer turns a handler panic into the standard 500 error envelope (chi's
// Recoverer writes a bare 500) and logs the panic with its stack, method,
// route and request id (H8). http.ErrAbortHandler is re-panicked, as net/http
// expects. If the handler had already started the response, the status cannot
// change; the panic is still logged.
func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler { //nolint:errorlint // sentinel compared by identity, as net/http does
				panic(rec)
			}
			err := fmt.Errorf("panic: %v", rec)
			route := ""
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				route = rctx.RoutePattern()
			}
			observability.LoggerFrom(r.Context()).Error("panic recovered",
				"err", err,
				"method", r.Method,
				"route", route,
				"path", r.URL.Path,
				"stack", string(debug.Stack()),
			)
			if ww.Status() != 0 {
				observability.RecordError(r.Context(), err)
				return
			}
			handlers.WriteAPIError(ww, r, apierr.Internal(err))
		}()
		next.ServeHTTP(ww, r)
	})
}
