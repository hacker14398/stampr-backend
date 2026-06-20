// Package wiring constructs runtime dependencies (adapters, etc.) from config.
package wiring

import (
	"github.com/redis/go-redis/v9"

	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/config"
)

// UserSessionStore builds the Redis-backed user session store.
func UserSessionStore(cfg *config.Config, rdb redis.Cmdable) *session.Store {
	return session.NewStore(rdb, session.Config{
		TTL:    cfg.SessionTTL,
		Secret: cfg.SessionSecret,
		Cookie: session.DefaultCookieConfig(
			cfg.SessionCookieName,
			cfg.SessionCookieDomain,
			cfg.SessionSecure,
			cfg.SessionTTL,
		),
	})
}
