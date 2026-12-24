//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

func TestOTPRepo_ActiveLifecycle(t *testing.T) {
	r := postgres.NewOTPRepo(newTestPool(t))
	ctx := context.Background()

	o := &domain.OTPCode{
		Phone:       "+919900001234",
		Purpose:     domain.OTPPurposeSignup,
		CodeHash:    "hash",
		MaxAttempts: 5,
		ExpiresAt:   time.Now().UTC().Add(10 * time.Minute),
	}
	if err := r.Create(ctx, o); err != nil {
		t.Fatalf("create: %v", err)
	}

	active, err := r.GetActive(ctx, o.Phone, o.Purpose)
	if err != nil || active.ID != o.ID {
		t.Fatalf("get active: %v %+v", err, active)
	}

	claimed, err := r.ClaimAttempt(ctx, o.Phone, o.Purpose)
	if err != nil || claimed.ID != o.ID || claimed.Attempts != 1 {
		t.Fatalf("claim attempt: %v %+v", err, claimed)
	}
	active, _ = r.GetActive(ctx, o.Phone, o.Purpose)
	if active.Attempts != 1 {
		t.Fatalf("attempts: %d", active.Attempts)
	}

	now := time.Now().UTC()
	if err := r.Consume(ctx, o.ID, now); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if _, err := r.GetActive(ctx, o.Phone, o.Purpose); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected no active otp after consume: %v", err)
	}
}

func TestOTPRepo_InvalidateActive(t *testing.T) {
	r := postgres.NewOTPRepo(newTestPool(t))
	ctx := context.Background()
	phone := "+919900005678"

	first := &domain.OTPCode{
		Phone: phone, Purpose: domain.OTPPurposeSignup, CodeHash: "a",
		MaxAttempts: 5, ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}
	second := &domain.OTPCode{
		Phone: phone, Purpose: domain.OTPPurposeSignup, CodeHash: "b",
		MaxAttempts: 5, ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}
	if err := r.Create(ctx, first); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := r.InvalidateActive(ctx, phone, domain.OTPPurposeSignup, time.Now().UTC()); err != nil {
		t.Fatalf("invalidate: %v", err)
	}
	if err := r.Create(ctx, second); err != nil {
		t.Fatalf("create second: %v", err)
	}
	active, err := r.GetActive(ctx, phone, domain.OTPPurposeSignup)
	if err != nil || active.ID != second.ID {
		t.Fatalf("active after reissue: %v %+v", err, active)
	}
}

// M2: attempts are claimed atomically, so N parallel guesses can never get
// more than max_attempts compares.
func TestOTPRepo_ClaimAttemptIsAtomic(t *testing.T) {
	r := postgres.NewOTPRepo(newTestPool(t))
	ctx := context.Background()
	phone := "+919900009999"
	_ = r.InvalidateActive(ctx, phone, domain.OTPPurposeSignup, time.Now().UTC())

	o := &domain.OTPCode{
		Phone: phone, Purpose: domain.OTPPurposeSignup, CodeHash: "h",
		MaxAttempts: 5, ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}
	if err := r.Create(ctx, o); err != nil {
		t.Fatalf("create: %v", err)
	}

	var granted atomic.Int32
	var wg sync.WaitGroup
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.ClaimAttempt(ctx, phone, domain.OTPPurposeSignup); err == nil {
				granted.Add(1)
			} else if !errors.Is(err, repo.ErrNotFound) {
				t.Errorf("claim: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := granted.Load(); got != 5 {
		t.Fatalf("granted %d attempts, want exactly 5", got)
	}
	// The code is exhausted: no further attempt can be claimed.
	if _, err := r.ClaimAttempt(ctx, phone, domain.OTPPurposeSignup); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("claim after exhaustion: got %v, want ErrNotFound", err)
	}
}
