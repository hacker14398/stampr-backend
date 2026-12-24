package ratelimit_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/ratelimit"
)

func testWindow(t *testing.T, max int, window time.Duration) (*ratelimit.WindowLimiter, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return ratelimit.NewWindowLimiter(rdb, "test:win:", max, window), mr
}

func TestWindowLimiterAllowsUpToMax(t *testing.T) {
	lim, _ := testWindow(t, 3, time.Hour)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		dec, err := lim.Allow(ctx, "1.2.3.4")
		if err != nil {
			t.Fatalf("allow %d: %v", i, err)
		}
		if dec.Locked {
			t.Fatalf("hit %d denied, want allowed", i)
		}
	}
	dec, err := lim.Allow(ctx, "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	if !dec.Locked {
		t.Fatal("4th hit allowed, want denied")
	}
	if dec.RetryAfter <= 0 || dec.RetryAfter > time.Hour {
		t.Fatalf("retry-after out of range: %v", dec.RetryAfter)
	}

	// A different key has its own budget.
	if dec, _ := lim.Allow(ctx, "5.6.7.8"); dec.Locked {
		t.Fatal("independent key denied")
	}
}

func TestWindowLimiterResetsAfterWindow(t *testing.T) {
	lim, mr := testWindow(t, 1, 30*time.Second)
	ctx := context.Background()

	if dec, _ := lim.Allow(ctx, "k"); dec.Locked {
		t.Fatal("first hit denied")
	}
	dec, _ := lim.Allow(ctx, "k")
	if !dec.Locked || dec.RetryAfter > 30*time.Second {
		t.Fatalf("second hit: %+v, want denied with Retry-After <= 30s", dec)
	}

	mr.FastForward(31 * time.Second)
	if dec, _ := lim.Allow(ctx, "k"); dec.Locked {
		t.Fatal("hit after window denied")
	}
}

// Concurrent hits must never let more than max through (the count and the
// expiry are set in one atomic script).
func TestWindowLimiterConcurrent(t *testing.T) {
	lim, _ := testWindow(t, 5, time.Hour)
	ctx := context.Background()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dec, err := lim.Allow(ctx, "shared")
			if err != nil {
				t.Error(err)
				return
			}
			if !dec.Locked {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 5 {
		t.Fatalf("allowed %d concurrent hits, want exactly 5", allowed)
	}
}

func TestUnlimited(t *testing.T) {
	for i := 0; i < 100; i++ {
		if dec, err := (ratelimit.Unlimited{}).Allow(context.Background(), "x"); err != nil || dec.Locked {
			t.Fatalf("unlimited denied: %+v %v", dec, err)
		}
	}
}

func TestSendBudgetCooldownAndHourlyCap(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	b := ratelimit.NewSendBudget(rdb, "test:otp:", 30*time.Second, 5, time.Hour)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		if dec, err := b.Allow(ctx, "+919800000001"); err != nil || dec.Locked {
			t.Fatalf("send %d: %+v %v", i, dec, err)
		}
		// A second send inside the cooldown is refused with Retry-After <= 30s
		// and does not consume the hourly allowance.
		dec, err := b.Allow(ctx, "+919800000001")
		if err != nil {
			t.Fatal(err)
		}
		if !dec.Locked || dec.RetryAfter > 30*time.Second {
			t.Fatalf("send %d inside cooldown: %+v, want denied with Retry-After <= 30s", i, dec)
		}
		mr.FastForward(31 * time.Second)
	}

	// The 6th send in the hour is refused until the hour is up.
	dec, err := b.Allow(ctx, "+919800000001")
	if err != nil {
		t.Fatal(err)
	}
	if !dec.Locked || dec.RetryAfter <= 30*time.Second {
		t.Fatalf("6th send: %+v, want denied with the hourly Retry-After", dec)
	}

	mr.FastForward(time.Hour)
	if dec, _ := b.Allow(ctx, "+919800000001"); dec.Locked {
		t.Fatal("send after the hour denied")
	}
}
