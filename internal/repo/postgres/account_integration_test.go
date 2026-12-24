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
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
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
	if err := r.UpdatePassword(ctx, acc.ID, "newhash"); err != nil {
		t.Fatalf("update password: %v", err)
	}
	if err := r.UpdateEmail(ctx, acc.ID, acc.Email, now); err != nil {
		t.Fatalf("update email: %v", err)
	}
	if err := r.TouchLastLogin(ctx, acc.ID, now); err != nil {
		t.Fatalf("touch last login: %v", err)
	}
	if v, err := r.MarkPhoneVerified(ctx, acc.ID, now); err != nil || v.PhoneVerifiedAt == nil {
		t.Fatalf("mark phone verified: %v / %+v", err, v)
	}
	updated, err := r.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if updated.PasswordHash != "newhash" || updated.EmailVerifiedAt == nil ||
		updated.LastLoginAt == nil || updated.PhoneVerifiedAt == nil {
		t.Errorf("update not persisted: %+v", updated)
	}
	if err := r.UpdatePassword(ctx, uuid.New(), "x"); !errors.Is(err, repo.ErrNotFound) {
		t.Errorf("update password on missing id: got %v, want ErrNotFound", err)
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

// Phase 1: full_name is stored at create, read back, replaced and cleared by
// a targeted write, and the database refuses an empty or over-long name.
func TestAccountRepo_FullName(t *testing.T) {
	r := postgres.NewAccountRepo(newTestPool(t))
	ctx := context.Background()

	name := "Asha Verma"
	acc := uniqueIndividual()
	acc.FullName = &name
	if err := r.Create(ctx, acc); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := r.GetByID(ctx, acc.ID)
	if err != nil || got.FullName == nil || *got.FullName != name {
		t.Fatalf("full name after create: %v / %v", got, err)
	}

	renamed := "Asha R. Verma"
	if err := r.UpdateFullName(ctx, acc.ID, &renamed); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got, _ := r.GetByEmail(ctx, acc.Email); got.FullName == nil || *got.FullName != renamed {
		t.Fatalf("full name after update: %v", got.FullName)
	}
	if err := r.UpdateFullName(ctx, acc.ID, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got, _ := r.GetByPhone(ctx, acc.Phone); got.FullName != nil {
		t.Fatalf("full name after clear: %q", *got.FullName)
	}

	for _, bad := range []string{"", strings.Repeat("x", 101)} {
		if err := r.UpdateFullName(ctx, acc.ID, &bad); err == nil {
			t.Errorf("database accepted full_name of %d characters", len(bad))
		}
	}
	if err := r.UpdateFullName(ctx, uuid.New(), &name); !errors.Is(err, repo.ErrNotFound) {
		t.Errorf("missing id: got %v, want ErrNotFound", err)
	}
}

// H5: the account and its consents are written in one transaction; a failing
// consent insert leaves no account behind.
func TestCreateAccountWithConsents_RollsBack(t *testing.T) {
	r := postgres.NewAccountRepo(newTestPool(t))
	ctx := context.Background()

	acc := uniqueIndividual()
	bad := []domain.Consent{{ConsentType: "not_a_consent_type", ConsentVersion: "v1", TextSnapshot: "x"}}
	if err := r.CreateAccountWithConsents(ctx, acc, bad, nil); err == nil {
		t.Fatal("expected the consent insert to fail")
	}
	if _, err := r.GetByEmail(ctx, acc.Email); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("account survived a failed signup transaction: %v", err)
	}
}

func TestCreateAccountWithConsents_Supersede(t *testing.T) {
	r := postgres.NewAccountRepo(newTestPool(t))
	ctx := context.Background()
	consents := []domain.Consent{{ConsentType: domain.ConsentTypeProcessing, ConsentVersion: "v1", TextSnapshot: "x"}}

	old := uniqueIndividual()
	if err := r.CreateAccountWithConsents(ctx, old, consents, nil); err != nil {
		t.Fatal(err)
	}
	replacement := uniqueIndividual()
	replacement.Email = old.Email
	if err := r.CreateAccountWithConsents(ctx, replacement, consents, []uuid.UUID{old.ID}); err != nil {
		t.Fatalf("supersede unverified: %v", err)
	}
	if _, err := r.GetByID(ctx, old.ID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("superseded account still present: %v", err)
	}

	// A verified account is never deleted, even if a racing signup asks to.
	if _, err := r.MarkPhoneVerified(ctx, replacement.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	third := uniqueIndividual()
	if err := r.CreateAccountWithConsents(ctx, third, consents, []uuid.UUID{replacement.ID}); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("supersede verified: got %v, want ErrConflict", err)
	}
	if _, err := r.GetByID(ctx, replacement.ID); err != nil {
		t.Fatalf("verified account was deleted: %v", err)
	}
	if _, err := r.GetByEmail(ctx, third.Email); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("third account should have rolled back: %v", err)
	}
}
