package cache

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Production-sane defaults applied when a Config field is left zero.
const (
	defaultDialTimeout    = 5 * time.Second
	defaultReadTimeout    = 3 * time.Second
	defaultWriteTimeout   = 3 * time.Second
	defaultConnectTimeout = 5 * time.Second
)

// Config controls the Redis client. URL is required; the rest fall back to the
// defaults above (PoolSize/MinIdleConns of 0 keep go-redis' own CPU-scaled
// defaults).
type Config struct {
	URL string

	PoolSize       int
	MinIdleConns   int
	DialTimeout    time.Duration
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	ConnectTimeout time.Duration // bound on the startup ping
}

// Connect builds a configured Redis client and validates it with a
// time-bounded ping. The caller owns the client and must call client.Close()
// on shutdown.
func Connect(ctx context.Context, cfg Config) (*redis.Client, error) {
	opts, err := redis.ParseURL(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}

	if cfg.PoolSize > 0 {
		opts.PoolSize = cfg.PoolSize
	}
	if cfg.MinIdleConns > 0 {
		opts.MinIdleConns = cfg.MinIdleConns
	}
	opts.DialTimeout = orDefault(cfg.DialTimeout, defaultDialTimeout)
	opts.ReadTimeout = orDefault(cfg.ReadTimeout, defaultReadTimeout)
	opts.WriteTimeout = orDefault(cfg.WriteTimeout, defaultWriteTimeout)

	client := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, orDefault(cfg.ConnectTimeout, defaultConnectTimeout))
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}

	return client, nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}
