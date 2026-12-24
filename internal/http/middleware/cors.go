package middleware

import (
	"net/http"
	"strings"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
)

const (
	corsAllowMethods  = "GET, POST, PUT, PATCH, DELETE"
	corsAllowHeaders  = "Content-Type, Authorization, Idempotency-Key, X-Request-Id, X-App-Version, X-Stampr-Client"
	corsExposeHeaders = "Retry-After, X-Request-Id"
	corsMaxAge        = "600"
)

// Origins is an exact-match allow-list of browser origins (scheme://host[:port]).
type Origins map[string]struct{}

// NewOrigins builds an allow-list. Config validation guarantees there is no
// "*" and no path; entries are compared exactly, so list every scheme/port.
func NewOrigins(list []string) Origins {
	o := make(Origins, len(list))
	for _, e := range list {
		if e = strings.TrimRight(strings.TrimSpace(e), "/"); e != "" {
			o[e] = struct{}{}
		}
	}
	return o
}

// Allowed reports whether origin is on the list.
func (o Origins) Allowed(origin string) bool {
	_, ok := o[origin]
	return ok
}

// CORS answers cross-origin requests from allow-listed origins with
// credentials (spec §9.10; the web apps use credentials: "include"). The
// request's own origin is echoed, never "*". Preflights from listed origins
// get 204; from anywhere else 403 origin_not_allowed. Simple requests from an
// unlisted origin pass through without CORS headers (the browser blocks the
// read; CSRF blocks unsafe methods). Requests for which skip returns true
// (server-to-server webhooks) get no CORS handling at all.
func CORS(allowed Origins, skip func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" || (skip != nil && skip(r)) {
				next.ServeHTTP(w, r)
				return
			}
			h := w.Header()
			h.Add("Vary", "Origin")
			preflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
			if preflight {
				h.Add("Vary", "Access-Control-Request-Method")
				h.Add("Vary", "Access-Control-Request-Headers")
			}

			if !allowed.Allowed(origin) {
				if preflight {
					handlers.WriteAPIError(w, r, apierr.OriginNotAllowed("origin "+origin+" is not allowed"))
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			if preflight {
				h.Set("Access-Control-Allow-Methods", corsAllowMethods)
				h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
				h.Set("Access-Control-Max-Age", corsMaxAge)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			h.Set("Access-Control-Expose-Headers", corsExposeHeaders)
			next.ServeHTTP(w, r)
		})
	}
}
