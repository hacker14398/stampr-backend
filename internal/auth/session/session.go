// Package session implements Redis-backed user sessions (spec §09.2, ADR-004).
package session

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// CookieName is the default user-session cookie (spec §09.2).
const CookieName = "user_session"

// DefaultTTL is the sliding session lifetime (30 days).
const DefaultTTL = 30 * 24 * time.Hour

// Mode says how a request authenticated.
type Mode string

const (
	// ModeCookie is the web login: the HttpOnly user_session cookie.
	ModeCookie Mode = "cookie"
	// ModeBearer is the mobile login: Authorization: Bearer <access token>.
	// Session.ID is then the token login's id (package token), never a token.
	ModeBearer Mode = "bearer"
)

// Session is the authenticated login attached to a request. For cookie
// logins it is the server-side record stored in Redis; for bearer logins it is
// built from the token login (package token). Handlers read AccountID and ID
// and do not care which; only logout and password change look at Mode.
type Session struct {
	ID         string    `json:"id"`
	AccountID  uuid.UUID `json:"account_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IPAddress  string    `json:"ip_address,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	// Mode is set when the session is loaded; it is not stored.
	Mode Mode `json:"-"`
}

// IsBearer reports whether the request authenticated with a bearer token.
func (s *Session) IsBearer() bool { return s.Mode == ModeBearer }

var (
	// ErrNotFound is returned when a session id does not exist or has expired.
	ErrNotFound = errors.New("session not found")
	// ErrInvalidID is returned for malformed session identifiers.
	ErrInvalidID = errors.New("invalid session id")
)
