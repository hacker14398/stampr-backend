//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/repo"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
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

	if err := r.IncrementAttempts(ctx, o.ID); err != nil {
		t.Fatalf("increment: %v", err)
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
