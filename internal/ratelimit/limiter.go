// Package ratelimit provides Redis-backed counters for throttling abusive
// request patterns. The first user is login throttling (spec §5.2): at most
// 5 failed attempts per 15-minute window per email+IP, then a 15-minute
// lockout.
package ratelimit

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// FailureLimiter counts failures per key within a fixed window and reports a
// key as locked once the count reaches Max. Each distinct caller (e.g. a
// specific endpoint) uses its own key prefix and policy.
type FailureLimiter struct {
	rdb    redis.Cmdable
	prefix string
	max    int64
	window time.Duration
}

// NewFailureLimiter returns a limiter that locks a key after max failures
// within window. Keys are stored as prefix+id.
func NewFailureLimiter(rdb redis.Cmdable, prefix string, max int, window time.Duration) *FailureLimiter {
	return &FailureLimiter{rdb: rdb, prefix: prefix, max: int64(max), window: window}
}

// Decision is the outcome of a Check.
type Decision struct {
	// Locked reports whether the key is currently over the limit.
	Locked bool
	// RetryAfter is the time until the lockout expires (only set when Locked).
	RetryAfter time.Duration
}

func (l *FailureLimiter) key(id string) string { return l.prefix + id }

// Check reports whether id is currently locked out, without mutating state.
func (l *FailureLimiter) Check(ctx context.Context, id string) (Decision, error) {
	count, err := l.rdb.Get(ctx, l.key(id)).Int64()
	if errors.Is(err, redis.Nil) {
		return Decision{}, nil
	}
	if err != nil {
		return Decision{}, err
	}
	if count < l.max {
		return Decision{}, nil
	}

	ttl, err := l.rdb.TTL(ctx, l.key(id)).Result()
	if err != nil {
		return Decision{}, err
	}
	if ttl < 0 {
		// No expiry set (shouldn't happen) — treat as just-expired.
		ttl = 0
	}
	return Decision{Locked: true, RetryAfter: ttl}, nil
}

// RecordFailure increments the failure count for id. The window TTL is applied
// on the first failure and refreshed on the failure that first reaches Max, so
// a tripped lockout always lasts the full window.
func (l *FailureLimiter) RecordFailure(ctx context.Context, id string) error {
	n, err := l.rdb.Incr(ctx, l.key(id)).Result()
	if err != nil {
		return err
	}
	if n == 1 || n == l.max {
		return l.rdb.Expire(ctx, l.key(id), l.window).Err()
	}
	return nil
}

// Reset clears the failure count for id, e.g. after a successful login.
func (l *FailureLimiter) Reset(ctx context.Context, id string) error {
	return l.rdb.Del(ctx, l.key(id)).Err()
}
