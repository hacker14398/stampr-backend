package session

import (
	"net"
	"net/http"

	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/http/handlers"
)

// Load loads an optional user session from the cookie, refreshes sliding TTL,
// and attaches it to the request context. Missing/invalid cookies are ignored.
func Load(store *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, err := IDFromRequest(r, store.cookie.Name, store.secret)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			sess, err := store.Get(r.Context(), id)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			if err := store.Refresh(r.Context(), sess); err != nil {
				next.ServeHTTP(w, r)
				return
			}
			r = r.WithContext(WithSession(r.Context(), sess))
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAuth rejects requests without a valid user session (401).
func RequireAuth(store *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := FromContext(r.Context()); ok {
				next.ServeHTTP(w, r)
				return
			}
			id, err := IDFromRequest(r, store.cookie.Name, store.secret)
			if err != nil {
				handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
				return
			}
			sess, err := store.Get(r.Context(), id)
			if err != nil {
				handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
				return
			}
			if err := store.Refresh(r.Context(), sess); err != nil {
				handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
				return
			}
			r = r.WithContext(WithSession(r.Context(), sess))
			next.ServeHTTP(w, r)
		})
	}
}

// ClientIP returns the client IP (host only, no port). The server's ClientIP
// middleware (internal/http/middleware) has already replaced RemoteAddr with
// the address resolved from trusted proxies only, so this value cannot be set
// by the client through X-Forwarded-For (H4).
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
