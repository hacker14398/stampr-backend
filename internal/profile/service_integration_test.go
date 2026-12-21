//go:build integration

package profile_test

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/email"
	emailfake "github.com/itachi47/stampr-backend/internal/email/fake"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/profile"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

const accountPassword = "supersecret123"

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

func makeIndividual(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo) *domain.Account {
	t.Helper()
	hash, err := password.Hash(accountPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	a := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("profile-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9199%08d", rand.Int64N(1_0000_0000)), // random: clock-derived numbers collide across runs (macOS clock is microsecond-grained)
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

func makeBusiness(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo) *domain.Account {
	t.Helper()
	hash, err := password.Hash(accountPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	legal := "Acme Pvt Ltd"
	a := &domain.Account{
		AccountType:       domain.AccountTypeBusiness,
		Email:             fmt.Sprintf("biz-%d@example.com", time.Now().UnixNano()),
		Phone:             fmt.Sprintf("+9199%08d", rand.Int64N(1_0000_0000)),
		PasswordHash:      hash,
		Status:            domain.AccountStatusActive,
		BusinessLegalName: &legal,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create business account: %v", err)
	}
	return a
}

// tokenFromEmail extracts the verification token the service embedded in the body.
func tokenFromEmail(t *testing.T, msg email.Message) string {
	t.Helper()
	const marker = "address: "
	i := strings.Index(msg.Text, marker)
	if i < 0 {
		t.Fatalf("token marker not found in email body: %q", msg.Text)
	}
	rest := msg.Text[i+len(marker):]
	return strings.SplitN(rest, "\n", 2)[0]
}

func newService(pool *pgxpool.Pool, mailer email.Provider) (*profile.Service, *postgres.AccountRepo) {
	accounts := postgres.NewAccountRepo(pool)
	tokens := postgres.NewEmailVerificationTokenRepo(pool)
	return profile.NewService(accounts, tokens, mailer, "no-reply@example.com"), accounts
}

func TestEmailChangeVerifyBeforeSwitch(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mailer := emailfake.New(slog.Default())
	svc, accounts := newService(pool, mailer)

	acc := makeIndividual(t, ctx, accounts)
	oldEmail := acc.Email
	newEmail := fmt.Sprintf("changed-%d@example.com", time.Now().UnixNano())

	res, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &newEmail})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !res.EmailChangePending || res.PendingEmail != strings.ToLower(newEmail) {
		t.Fatalf("expected pending change to %q, got %+v", newEmail, res)
	}

	// Account email is unchanged until verification.
	got, err := accounts.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if !strings.EqualFold(got.Email, oldEmail) {
		t.Fatalf("email switched before verification: %q", got.Email)
	}

	// Token was mailed to the NEW address.
	msg, ok := mailer.LastMessage(email.Address(strings.ToLower(newEmail)))
	if !ok {
		t.Fatal("no verification email sent to new address")
	}
	token := tokenFromEmail(t, msg)

	// Confirm switches the email and marks it verified.
	confirmed, err := svc.ConfirmEmailChange(ctx, acc.ID, token)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !strings.EqualFold(confirmed.Email, newEmail) {
		t.Fatalf("email not switched: %q", confirmed.Email)
	}
	if confirmed.EmailVerifiedAt == nil {
		t.Fatal("email not marked verified after confirm")
	}

	// Token is single-use.
	if _, err := svc.ConfirmEmailChange(ctx, acc.ID, token); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("want validation_failed on reused token, got %v", err)
	}
}

func TestEmailChangeConflict(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mailer := emailfake.New(slog.Default())
	svc, accounts := newService(pool, mailer)

	taken := makeIndividual(t, ctx, accounts)
	acc := makeIndividual(t, ctx, accounts)

	_, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &taken.Email})
	if !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("want conflict for taken email, got %v", err)
	}
}

func TestBusinessAddressUpdate(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mailer := emailfake.New(slog.Default())
	svc, accounts := newService(pool, mailer)

	acc := makeBusiness(t, ctx, accounts)
	addr := map[string]any{"line1": "1 MG Road", "city": "Bengaluru", "country": "IN"}

	res, err := svc.Update(ctx, acc.ID, profile.UpdateInput{BusinessAddress: addr, SetBusinessAddress: true})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res.EmailChangePending {
		t.Fatal("unexpected pending email change")
	}

	got, err := accounts.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if got.BusinessAddress["city"] != "Bengaluru" {
		t.Fatalf("business_address not persisted: %+v", got.BusinessAddress)
	}
}

func TestBusinessAddressRejectedForIndividual(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mailer := emailfake.New(slog.Default())
	svc, accounts := newService(pool, mailer)

	acc := makeIndividual(t, ctx, accounts)
	_, err := svc.Update(ctx, acc.ID, profile.UpdateInput{
		BusinessAddress:    map[string]any{"line1": "x"},
		SetBusinessAddress: true,
	})
	if !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("want validation_failed for individual business_address, got %v", err)
	}
}
