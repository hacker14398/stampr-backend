package ratelimit_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/ratelimit"
)

func testLimiter(t *testing.T, max int, window time.Duration) (*ratelimit.FailureLimiter, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return ratelimit.NewFailureLimiter(rdb, "test:fail:", max, window), mr
}

func TestLocksAfterMaxFailures(t *testing.T) {
	lim, _ := testLimiter(t, 3, 15*time.Minute)
	ctx := context.Background()
	const id = "alice@example.com|1.2.3.4"

	for i := 0; i < 3; i++ {
		dec, err := lim.Check(ctx, id)
		if err != nil {
			t.Fatalf("check %d: %v", i, err)
		}
		if dec.Locked {
			t.Fatalf("locked too early at attempt %d", i)
		}
		if err := lim.RecordFailure(ctx, id); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}

	dec, err := lim.Check(ctx, id)
	if err != nil {
		t.Fatalf("final check: %v", err)
	}
	if !dec.Locked {
		t.Fatal("want locked after reaching max failures")
	}
	if dec.RetryAfter <= 0 || dec.RetryAfter > 15*time.Minute {
		t.Fatalf("retry-after out of range: %v", dec.RetryAfter)
	}
}

func TestResetClearsCount(t *testing.T) {
	lim, _ := testLimiter(t, 3, 15*time.Minute)
	ctx := context.Background()
	const id = "bob@example.com|1.2.3.4"

	for i := 0; i < 3; i++ {
		if err := lim.RecordFailure(ctx, id); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if err := lim.Reset(ctx, id); err != nil {
		t.Fatalf("reset: %v", err)
	}

	dec, err := lim.Check(ctx, id)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if dec.Locked {
		t.Fatal("want unlocked after reset")
	}
}

func TestLockoutExpiresWithWindow(t *testing.T) {
	lim, mr := testLimiter(t, 2, 15*time.Minute)
	ctx := context.Background()
	const id = "carol@example.com|1.2.3.4"

	for i := 0; i < 2; i++ {
		if err := lim.RecordFailure(ctx, id); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if dec, _ := lim.Check(ctx, id); !dec.Locked {
		t.Fatal("want locked")
	}

	mr.FastForward(15 * time.Minute)

	dec, err := lim.Check(ctx, id)
	if err != nil {
		t.Fatalf("check after window: %v", err)
	}
	if dec.Locked {
		t.Fatal("want unlocked after window elapses")
	}
}
