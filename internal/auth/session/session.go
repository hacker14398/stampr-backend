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

// Session is the server-side user session record stored in Redis.
type Session struct {
	ID         string    `json:"id"`
	AccountID  uuid.UUID `json:"account_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IPAddress  string    `json:"ip_address,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
}

var (
	// ErrNotFound is returned when a session id does not exist or has expired.
	ErrNotFound = errors.New("session not found")
	// ErrInvalidID is returned for malformed session identifiers.
	ErrInvalidID = errors.New("invalid session id")
)
