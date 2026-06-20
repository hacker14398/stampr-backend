//go:build integration

// Integration tests run against a real Postgres with migrations applied.
//
//	make migrate-up                          # apply schema to your DB
//	TEST_DATABASE_URL=$DATABASE_URL \
//	  go test -tags=integration ./internal/repo/postgres/...
//
// The test is skipped when TEST_DATABASE_URL is unset.
package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/repo"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func uniqueIndividual() *domain.Account {
	n := time.Now().UnixNano()
	return &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("user-%d@example.com", n),
		Phone:        fmt.Sprintf("+9198%08d", n%100000000),
		PasswordHash: "hash",
	}
}

func TestAccountRepo_CRUD(t *testing.T) {
	r := postgres.NewAccountRepo(newTestPool(t))
	ctx := context.Background()

	acc := uniqueIndividual()
	if err := r.Create(ctx, acc); err != nil {
		t.Fatalf("create: %v", err)
	}
	if acc.ID == uuid.Nil {
		t.Fatal("expected ID to be populated")
	}
	if acc.CreatedAt.IsZero() || acc.UpdatedAt.IsZero() {
		t.Fatal("expected timestamps to be populated")
	}

	byID, err := r.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get by id: %v", err)
	}
	if byID.Email != acc.Email || byID.Status != domain.AccountStatusActive {
		t.Errorf("unexpected account: %+v", byID)
	}

	if byEmail, err := r.GetByEmail(ctx, acc.Email); err != nil || byEmail.ID != acc.ID {
		t.Errorf("get by email: %v / %v", byEmail, err)
	}
	if byPhone, err := r.GetByPhone(ctx, acc.Phone); err != nil || byPhone.ID != acc.ID {
		t.Errorf("get by phone: %v / %v", byPhone, err)
	}

	now := time.Now().UTC()
	acc.PasswordHash = "newhash"
	acc.EmailVerifiedAt = &now
	if err := r.Update(ctx, acc); err != nil {
		t.Fatalf("update: %v", err)
	}
	updated, err := r.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if updated.PasswordHash != "newhash" || updated.EmailVerifiedAt == nil {
		t.Errorf("update not persisted: %+v", updated)
	}

	// Duplicate email -> conflict.
	dup := uniqueIndividual()
	dup.Email = acc.Email
	if err := r.Create(ctx, dup); !errors.Is(err, repo.ErrConflict) {
		t.Errorf("duplicate email: got %v, want ErrConflict", err)
	}

	// Missing id -> not found.
	if _, err := r.GetByID(ctx, uuid.New()); !errors.Is(err, repo.ErrNotFound) {
		t.Errorf("missing id: got %v, want ErrNotFound", err)
	}
}
