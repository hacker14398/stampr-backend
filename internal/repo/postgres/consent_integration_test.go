//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

func TestConsentRepo_CreateListRevoke(t *testing.T) {
	pool := newTestPool(t)
	accounts := postgres.NewAccountRepo(pool)
	consents := postgres.NewConsentRepo(pool)
	ctx := context.Background()

	acc := uniqueIndividual()
	if err := accounts.Create(ctx, acc); err != nil {
		t.Fatalf("create account: %v", err)
	}

	ip := "192.168.1.10"
	ua := "integration-test/1.0"
	c := &domain.Consent{
		AccountID:      acc.ID,
		ConsentType:    domain.ConsentTypeProcessing,
		ConsentVersion: "v1.0",
		TextSnapshot:   "I agree to data processing.",
		IPAddress:      &ip,
		UserAgent:      &ua,
	}
	if err := consents.Create(ctx, c); err != nil {
		t.Fatalf("create consent: %v", err)
	}
	if c.ID == uuid.Nil || c.GrantedAt.IsZero() {
		t.Fatalf("expected id and granted_at to be populated: %+v", c)
	}

	list, err := consents.ListByAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list len: got %d, want 1", len(list))
	}
	if !list[0].IsActive() || list[0].TextSnapshot != c.TextSnapshot {
		t.Fatalf("unexpected consent: %+v", list[0])
	}

	revokedAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := consents.Revoke(ctx, c.ID, revokedAt); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	list, err = consents.ListByAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("list after revoke: %v", err)
	}
	if len(list) != 1 || list[0].RevokedAt == nil {
		t.Fatalf("expected revoked consent in history: %+v", list)
	}

	if err := consents.Revoke(ctx, c.ID, revokedAt); !errors.Is(err, repo.ErrNotFound) {
		t.Errorf("double revoke: got %v, want ErrNotFound", err)
	}
	if err := consents.Revoke(ctx, uuid.New(), revokedAt); !errors.Is(err, repo.ErrNotFound) {
		t.Errorf("missing id revoke: got %v, want ErrNotFound", err)
	}
}

func TestConsentRepo_MultipleGrantsHistory(t *testing.T) {
	pool := newTestPool(t)
	accounts := postgres.NewAccountRepo(pool)
	consents := postgres.NewConsentRepo(pool)
	ctx := context.Background()

	acc := uniqueIndividual()
	if err := accounts.Create(ctx, acc); err != nil {
		t.Fatalf("create account: %v", err)
	}

	first := &domain.Consent{
		AccountID:      acc.ID,
		ConsentType:    domain.ConsentTypeMarketingEmail,
		ConsentVersion: "v1.0",
		TextSnapshot:   "Marketing email v1",
	}
	second := &domain.Consent{
		AccountID:      acc.ID,
		ConsentType:    domain.ConsentTypeMarketingEmail,
		ConsentVersion: "v1.1",
		TextSnapshot:   "Marketing email v1.1",
	}
	if err := consents.Create(ctx, first); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := consents.Revoke(ctx, first.ID, time.Now().UTC()); err != nil {
		t.Fatalf("revoke first: %v", err)
	}
	if err := consents.Create(ctx, second); err != nil {
		t.Fatalf("create second: %v", err)
	}

	list, err := consents.ListByAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("history len: got %d, want 2", len(list))
	}
	if list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("expected newest first: %+v", list)
	}
}
