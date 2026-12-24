//go:build integration

package applicant_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/applicant"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func testCipher(t *testing.T) fieldcrypt.Cipher {
	t.Helper()
	c, err := fieldcrypt.NewAESCipher("itest-enc-secret", "itest-index-secret")
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	return c
}

func makeAccount(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo) *domain.Account {
	t.Helper()
	hash, err := password.Hash("supersecret123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	a := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("appl-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

func ptr(s string) *string { return &s }

func newService(pool *pgxpool.Pool, cipher fieldcrypt.Cipher) *applicant.Service {
	return applicant.NewService(postgres.NewApplicantRepo(pool, cipher))
}

func baseCreate() applicant.CreateInput {
	return applicant.CreateInput{
		FirstName:      "Ada",
		LastName:       "Lovelace",
		DateOfBirth:    time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC),
		Gender:         domain.GenderFemale,
		Nationality:    "IND",
		PassportNumber: ptr("Z9876543"),
	}
}

func TestApplicantLifecycle(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	cipher := testCipher(t)
	svc := newService(pool, cipher)

	acc := makeAccount(t, ctx, accounts)

	created, err := svc.Create(ctx, acc.ID, baseCreate())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID.String() == "" {
		t.Fatal("no id assigned")
	}
	if created.PassportNumberLast4 == nil || *created.PassportNumberLast4 != "6543" {
		t.Fatalf("last4 = %v, want 6543", created.PassportNumberLast4)
	}

	// Get returns last4 but never the full number.
	got, err := svc.Get(ctx, acc.ID, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.PassportNumber != nil {
		t.Fatal("Get must not expose the full passport number")
	}
	if got.PassportNumberLast4 == nil || *got.PassportNumberLast4 != "6543" {
		t.Fatalf("get last4 = %v", got.PassportNumberLast4)
	}

	// List shows exactly one.
	list, err := svc.List(ctx, acc.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list len = %d, want 1", len(list))
	}

	// Update last name + passport number.
	updated, err := svc.Update(ctx, acc.ID, created.ID, applicant.UpdateInput{
		LastName:       ptr("Byron"),
		PassportNumber: ptr("K1112223"),
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.LastName != "Byron" {
		t.Fatalf("last name = %q", updated.LastName)
	}
	if updated.PassportNumberLast4 == nil || *updated.PassportNumberLast4 != "2223" {
		t.Fatalf("updated last4 = %v, want 2223", updated.PassportNumberLast4)
	}

	// Delete then Get → not found.
	if err := svc.Delete(ctx, acc.ID, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Get(ctx, acc.ID, created.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("want not_found after delete, got %v", err)
	}
}

func TestPassportUniquenessPerAccount(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newService(pool, testCipher(t))

	acc := makeAccount(t, ctx, accounts)
	if _, err := svc.Create(ctx, acc.ID, baseCreate()); err != nil {
		t.Fatalf("first create: %v", err)
	}
	// Same passport, different casing/spacing → normalized to the same blind index.
	dup := baseCreate()
	dup.PassportNumber = ptr(" z9876543 ")
	if _, err := svc.Create(ctx, acc.ID, dup); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("want conflict on duplicate passport, got %v", err)
	}
}

func TestOwnershipScoping(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newService(pool, testCipher(t))

	owner := makeAccount(t, ctx, accounts)
	other := makeAccount(t, ctx, accounts)

	created, err := svc.Create(ctx, owner.ID, baseCreate())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Another account cannot read it.
	if _, err := svc.Get(ctx, other.ID, created.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("want not_found for non-owner, got %v", err)
	}
	// Nor delete it.
	if err := svc.Delete(ctx, other.ID, created.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("want not_found deleting as non-owner, got %v", err)
	}
}

func TestPassportEncryptedAtRest(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newService(pool, testCipher(t))

	acc := makeAccount(t, ctx, accounts)
	created, err := svc.Create(ctx, acc.ID, baseCreate())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	var enc []byte
	var last4 string
	err = pool.QueryRow(ctx,
		`SELECT passport_number_enc, passport_number_last4 FROM applicants WHERE id=$1::uuid`,
		created.ID.String()).Scan(&enc, &last4)
	if err != nil {
		t.Fatalf("query raw: %v", err)
	}
	if len(enc) == 0 {
		t.Fatal("passport_number_enc is empty")
	}
	if bytes.Contains(enc, []byte("Z9876543")) {
		t.Fatal("plaintext passport number found in stored ciphertext")
	}
	if last4 != "6543" {
		t.Fatalf("stored last4 = %q", last4)
	}
}
