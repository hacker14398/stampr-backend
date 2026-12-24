package session

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/observability"
)

// Load attaches the request's login, if any, to the context: a bearer access
// token when the request carries Authorization: Bearer (and the store accepts
// bearer tokens), otherwise the session cookie, whose sliding TTL it refreshes.
// Missing or invalid credentials are ignored here; RequireAuth rejects them.
func Load(store *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sess, err := store.authenticate(r); err == nil {
				r = r.WithContext(WithSession(r.Context(), sess))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAuth rejects requests without a valid login (401 unauthenticated).
// A bearer request is judged by its token alone: the CSRF middleware has
// already dropped its cookies, and a bad token never falls back to a cookie.
// A Redis failure while checking a bearer token is a 500, so a mobile client
// does not discard a good token during an outage.
func RequireAuth(store *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := FromContext(r.Context()); ok {
				next.ServeHTTP(w, r)
				return
			}
			sess, err := store.authenticate(r)
			if err != nil {
				if _, bearer := BearerToken(r); bearer && !errors.Is(err, ErrNotFound) {
					observability.LoggerFrom(r.Context()).Error("bearer token check failed", "err", err)
					handlers.WriteAPIError(w, r, apierr.Internal(err))
					return
				}
				handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
				return
			}
			r = r.WithContext(WithSession(r.Context(), sess))
			next.ServeHTTP(w, r)
		})
	}
}

// authenticate resolves the request's credentials: the bearer token if one is
// present, otherwise the session cookie (refreshing its sliding TTL).
func (s *Store) authenticate(r *http.Request) (*Session, error) {
	if tok, ok := BearerToken(r); ok {
		if s.bearer == nil {
			return nil, ErrNotFound
		}
		sess, err := s.bearer.Authenticate(r.Context(), tok)
		if err != nil {
			return nil, err
		}
		sess.Mode = ModeBearer
		return sess, nil
	}
	id, err := IDFromRequest(r, s.cookie.Name, s.secret)
	if err != nil {
		return nil, err
	}
	sess, err := s.Get(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if err := s.Refresh(r.Context(), sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// BearerToken returns the token of an "Authorization: Bearer <token>" header.
// The parsing matches the CSRF middleware's bearer exemption exactly, so every
// request whose cookies CSRF dropped is judged by its token here.
func BearerToken(r *http.Request) (string, bool) {
	scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	tok = strings.TrimSpace(tok)
	if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
		return "", false
	}
	return tok, true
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
