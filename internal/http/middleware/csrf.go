package middleware

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
)

// CSRFConfig configures CSRF.
type CSRFConfig struct {
	// Allowed is the same allow-list CORS uses.
	Allowed Origins
	// SessionCookie is the name of the session cookie (user_session).
	SessionCookie string
	// AllowMissingOrigin lets a cookie-carrying request with neither Origin
	// nor Referer through (curl/Postman). Development only.
	AllowMissingOrigin bool
	// Exempt skips the check (the HMAC-authenticated Razorpay webhook).
	Exempt func(*http.Request) bool
}

// CSRF protects cookie-authenticated writes (plan "Web login" rule; the
// session cookie is also SameSite=Lax). For POST, PUT, PATCH and DELETE:
//
//   - Requests carrying Authorization: Bearer are exempt, and their cookies are
//     dropped so a bearer request can never also ride on a session cookie.
//     (A browser cannot add that header cross-site without a CORS preflight,
//     which only allow-listed origins pass.)
//   - If Origin is present it must be allow-listed ("null" never is). This
//     also covers login CSRF, which carries no session cookie.
//   - Otherwise a Referer, if present, must have an allow-listed origin.
//   - With neither header, a request that carries the session cookie is
//     refused unless AllowMissingOrigin (development). One without the cookie
//     has no ambient credential to abuse and passes (non-browser clients).
//
// Rejections are 403 origin_not_allowed.
func CSRF(cfg CSRFConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hasBearer(r) {
				r = r.Clone(r.Context())
				r.Header.Del("Cookie")
				next.ServeHTTP(w, r)
				return
			}
			if safeMethod(r.Method) || (cfg.Exempt != nil && cfg.Exempt(r)) {
				next.ServeHTTP(w, r)
				return
			}

			if origin := r.Header.Get("Origin"); origin != "" {
				if origin == "null" || !cfg.Allowed.Allowed(origin) {
					reject(w, r, "cross-site request refused: origin "+origin+" is not allowed")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if ref := r.Header.Get("Referer"); ref != "" {
				if o := refererOrigin(ref); o == "" || !cfg.Allowed.Allowed(o) {
					reject(w, r, "cross-site request refused: referer origin is not allowed")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if !cfg.AllowMissingOrigin && hasCookie(r, cfg.SessionCookie) {
				reject(w, r, "cross-site request refused: Origin header required for cookie-authenticated requests")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func reject(w http.ResponseWriter, r *http.Request, msg string) {
	handlers.WriteAPIError(w, r, apierr.OriginNotAllowed(msg))
}

func safeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	}
	return false
}

func hasBearer(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return ok && strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(token) != ""
}

func hasCookie(r *http.Request, name string) bool {
	if name == "" {
		return len(r.Cookies()) > 0
	}
	_, err := r.Cookie(name)
	return err == nil
}

// refererOrigin returns scheme://host[:port] of a Referer URL, or "".
func refererOrigin(ref string) string {
	u, err := url.Parse(ref)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
