// Package wiring constructs runtime dependencies (adapters, etc.) from config.
package wiring

import (
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/auth/token"
	"github.com/hacker14398/stampr-backend/internal/config"
)

// UserSessionStore builds the Redis-backed user session store. Pass the
// bearer token store to accept Authorization: Bearer wherever the session
// cookie is accepted (nil: cookie only).
func UserSessionStore(cfg *config.Config, rdb redis.Cmdable, bearer *token.Store) *session.Store {
	store := session.NewStore(rdb, session.Config{
		TTL:    cfg.SessionTTL,
		Secret: cfg.SessionSecret,
		Cookie: session.DefaultCookieConfig(
			cfg.SessionCookieName,
			cfg.SessionCookieDomain,
			cfg.SessionSecure,
			cfg.SessionTTL,
		),
	})
	if bearer != nil {
		store.WithBearer(bearer)
	}
	return store
}

// BearerTokenStore builds the mobile apps' token store (15-minute access,
// 30-day single-use refresh tokens; Phase 1 contract §2).
func BearerTokenStore(rdb redis.Cmdable) *token.Store {
	return token.NewStore(rdb, token.Config{})
}
