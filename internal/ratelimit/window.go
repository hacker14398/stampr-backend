package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Allower is the per-route request limiter contract used by handlers. A
// *WindowLimiter satisfies it; Unlimited is the no-op used when limits are
// switched off (development only) or in tests.
type Allower interface {
	Allow(ctx context.Context, id string) (Decision, error)
}

// windowScript atomically counts one hit in a fixed window and returns the new
// count plus the window's remaining time in milliseconds. The expiry is set on
// the first hit and repaired if it is ever missing, so a key can never become
// a permanent lockout.
var windowScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

// WindowLimiter allows at most Max hits per key in a fixed Window (spec §9.7
// layer 2). Every call to Allow counts as a hit, including denied ones, so a
// client hammering a limited route does not earn extra attempts. Keys are
// stored as prefix+id.
type WindowLimiter struct {
	rdb    redis.Scripter
	prefix string
	max    int64
	window time.Duration
}

// NewWindowLimiter returns a fixed-window limiter: max hits per window per key.
func NewWindowLimiter(rdb redis.Scripter, prefix string, max int, window time.Duration) *WindowLimiter {
	return &WindowLimiter{rdb: rdb, prefix: prefix, max: int64(max), window: window}
}

// Allow records one hit for id and reports whether it is within the limit.
// When denied, RetryAfter is the time until the window resets (at least 1 s).
func (l *WindowLimiter) Allow(ctx context.Context, id string) (Decision, error) {
	res, err := windowScript.Run(ctx, l.rdb, []string{l.prefix + id}, l.window.Milliseconds()).Int64Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("rate limit %s: %w", l.prefix, err)
	}
	if len(res) != 2 {
		return Decision{}, fmt.Errorf("rate limit %s: unexpected script result %v", l.prefix, res)
	}
	count, ttl := res[0], time.Duration(res[1])*time.Millisecond
	if count <= l.max {
		return Decision{}, nil
	}
	if ttl < time.Second {
		ttl = time.Second
	}
	return Decision{Locked: true, RetryAfter: ttl}, nil
}

// Unlimited never limits. Used when DISABLE_RATE_LIMITS=true (development
// only) and as the default when a handler is built without a limiter.
type Unlimited struct{}

// Allow always allows.
func (Unlimited) Allow(context.Context, string) (Decision, error) { return Decision{}, nil }

// budgetScript implements SendBudget atomically. KEYS[1] is the cooldown key,
// KEYS[2] the window counter. ARGV: cooldown ms, max, window ms. A denied call
// consumes nothing, so pressing "resend" during the cooldown does not burn the
// hourly allowance.
var budgetScript = redis.NewScript(`
local cd = redis.call('PTTL', KEYS[1])
if cd > 0 then
  return {0, cd}
end
local n = tonumber(redis.call('GET', KEYS[2]) or '0')
if n >= tonumber(ARGV[2]) then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl < 0 then
    redis.call('PEXPIRE', KEYS[2], ARGV[3])
    ttl = tonumber(ARGV[3])
  end
  return {0, ttl}
end
n = redis.call('INCR', KEYS[2])
if n == 1 then
  redis.call('PEXPIRE', KEYS[2], ARGV[3])
end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
return {1, 0}
`)

// SendBudget limits an expensive action (an SMS send) per key: at most one per
// Cooldown and at most Max per Window. Only allowed calls are counted.
type SendBudget struct {
	rdb      redis.Scripter
	prefix   string
	cooldown time.Duration
	max      int
	window   time.Duration
}

// NewSendBudget returns a budget of one action per cooldown and max per window.
func NewSendBudget(rdb redis.Scripter, prefix string, cooldown time.Duration, max int, window time.Duration) *SendBudget {
	return &SendBudget{rdb: rdb, prefix: prefix, cooldown: cooldown, max: max, window: window}
}

// Allow reserves one action for id, or reports when the next one is possible.
func (b *SendBudget) Allow(ctx context.Context, id string) (Decision, error) {
	keys := []string{b.prefix + "cooldown:" + id, b.prefix + "window:" + id}
	res, err := budgetScript.Run(ctx, b.rdb, keys,
		b.cooldown.Milliseconds(), b.max, b.window.Milliseconds()).Int64Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("send budget %s: %w", b.prefix, err)
	}
	if len(res) != 2 {
		return Decision{}, fmt.Errorf("send budget %s: unexpected script result %v", b.prefix, res)
	}
	if res[0] == 1 {
		return Decision{}, nil
	}
	retry := time.Duration(res[1]) * time.Millisecond
	if retry < time.Second {
		retry = time.Second
	}
	return Decision{Locked: true, RetryAfter: retry}, nil
}
