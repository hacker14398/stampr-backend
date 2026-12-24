//go:build integration

package profile_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/email"
	emailfake "github.com/hacker14398/stampr-backend/internal/email/fake"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/profile"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/weblink"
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

// tokenFromEmail extracts the token from the verification link in the body
// (contract §7: {WEB_BASE_URL}/verify-email?token=<token>).
func tokenFromEmail(t *testing.T, msg email.Message) string {
	t.Helper()
	const marker = "http://localhost:3000/verify-email?token="
	i := strings.Index(msg.Text, marker)
	if i < 0 {
		t.Fatalf("verification link not found in email body: %q", msg.Text)
	}
	rest := msg.Text[i+len(marker):]
	return strings.SplitN(rest, "\n", 2)[0]
}

func newService(pool *pgxpool.Pool, mailer email.Provider) (*profile.Service, *postgres.AccountRepo) {
	accounts := postgres.NewAccountRepo(pool)
	tokens := postgres.NewEmailVerificationTokenRepo(pool)
	return profile.NewService(accounts, tokens, mailer, "no-reply@example.com", weblink.New("http://localhost:3000")), accounts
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

// Phase 1: full_name edits (same rules as signup; individuals cannot clear).
func TestFullNameUpdate(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, accounts := newService(pool, emailfake.New(slog.Default()))

	ind := makeIndividual(t, ctx, accounts)
	name := "  Kavya   Iyer "
	res, err := svc.Update(ctx, ind.ID, profile.UpdateInput{FullName: &name, SetFullName: true})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res.Account.FullName == nil || *res.Account.FullName != "Kavya   Iyer" || res.Account.DisplayName() != "Kavya" {
		t.Fatalf("result %v", res.Account.FullName)
	}
	stored, _ := accounts.GetByID(ctx, ind.ID)
	if stored.FullName == nil || *stored.FullName != "Kavya   Iyer" {
		t.Fatalf("stored %v", stored.FullName)
	}
	if _, err := svc.Update(ctx, ind.ID, profile.UpdateInput{SetFullName: true}); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("individual clear: %v", err)
	}
	if stored, _ := accounts.GetByID(ctx, ind.ID); stored.FullName == nil {
		t.Fatal("individual name cleared")
	}

	biz := makeBusiness(t, ctx, accounts)
	bizName := "Ravi Kumar"
	if _, err := svc.Update(ctx, biz.ID, profile.UpdateInput{FullName: &bizName, SetFullName: true}); err != nil {
		t.Fatal(err)
	}
	res, err = svc.Update(ctx, biz.ID, profile.UpdateInput{SetFullName: true})
	if err != nil || res.Account.FullName != nil || res.Account.DisplayName() != "Acme Pvt Ltd" {
		t.Fatalf("business clear: %v %v", err, res)
	}

	// A rejected name leaves the email change unstarted (validate before any
	// side effect).
	mailer := emailfake.New(slog.Default())
	svc2, _ := newService(pool, mailer)
	newEmail := fmt.Sprintf("never-%d@example.com", time.Now().UnixNano())
	long := strings.Repeat("x", 101)
	if _, err := svc2.Update(ctx, ind.ID, profile.UpdateInput{Email: &newEmail, FullName: &long, SetFullName: true}); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("long name: %v", err)
	}
	if _, sent := mailer.LastMessage(email.Address(newEmail)); sent {
		t.Fatal("verification mail sent despite a rejected field")
	}
}

// pendingIs asserts what GET /me will report (contract addendum).
func pendingIs(t *testing.T, ctx context.Context, svc *profile.Service, id uuid.UUID, want string) {
	t.Helper()
	got, err := svc.PendingEmailChange(ctx, id)
	if err != nil {
		t.Fatalf("pending email change: %v", err)
	}
	if got != want {
		t.Fatalf("pending email = %q, want %q", got, want)
	}
}

func TestPendingEmailChange(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	mailer := emailfake.New(slog.Default())
	svc, accounts := newService(pool, mailer)
	acc := makeIndividual(t, ctx, accounts)
	other := makeIndividual(t, ctx, accounts)

	pendingIs(t, ctx, svc, acc.ID, "")

	first := fmt.Sprintf("first-%d@example.com", time.Now().UnixNano())
	if _, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &first}); err != nil {
		t.Fatalf("update: %v", err)
	}
	pendingIs(t, ctx, svc, acc.ID, first)
	pendingIs(t, ctx, svc, other.ID, "") // scoped to the account

	// A second request replaces the first.
	second := fmt.Sprintf("second-%d@example.com", time.Now().UnixNano())
	if _, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &second}); err != nil {
		t.Fatalf("update: %v", err)
	}
	pendingIs(t, ctx, svc, acc.ID, second)

	// An edit that does not touch the email still reports the pending change.
	name := "Asha Verma"
	res, err := svc.Update(ctx, acc.ID, profile.UpdateInput{FullName: &name, SetFullName: true})
	if err != nil {
		t.Fatalf("update name: %v", err)
	}
	if !res.EmailChangePending || res.PendingEmail != second {
		t.Fatalf("PATCH result = %+v, want pending %q", res, second)
	}

	// Expired: no longer pending.
	if _, err := pool.Exec(ctx, `UPDATE email_verification_tokens SET expires_at = now() - interval '1 second' WHERE account_id = $1`, acc.ID); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	pendingIs(t, ctx, svc, acc.ID, "")

	// Confirmed: no longer pending.
	third := fmt.Sprintf("third-%d@example.com", time.Now().UnixNano())
	if _, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &third}); err != nil {
		t.Fatalf("update: %v", err)
	}
	pendingIs(t, ctx, svc, acc.ID, third)
	msg, ok := mailer.LastMessage(email.Address(third))
	if !ok {
		t.Fatal("no verification email sent")
	}
	if _, err := svc.ConfirmEmailChange(ctx, acc.ID, tokenFromEmail(t, msg)); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	pendingIs(t, ctx, svc, acc.ID, "")
}

// failingMailer refuses every send.
type failingMailer struct{}

func (failingMailer) Send(context.Context, email.Address, email.Address, email.Message) error {
	return email.ErrTransient
}

// When the verification mail cannot be sent the token is retired, so GET /me
// does not show a change the user has no link for.
func TestEmailChangeSendFailureLeavesNothingPending(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, accounts := newService(pool, failingMailer{})
	acc := makeIndividual(t, ctx, accounts)

	addr := fmt.Sprintf("unsent-%d@example.com", time.Now().UnixNano())
	if _, err := svc.Update(ctx, acc.ID, profile.UpdateInput{Email: &addr}); !errors.Is(err, email.ErrTransient) {
		t.Fatalf("update error = %v, want the send error", err)
	}
	pendingIs(t, ctx, svc, acc.ID, "")
}
