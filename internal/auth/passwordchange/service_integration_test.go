//go:build integration

package passwordchange_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordchange"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/sms"
	smsfake "github.com/hacker14398/stampr-backend/internal/sms/fake"
)

const currentPassword = "supersecret123"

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

func testSessions(t *testing.T) *session.Store {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", false, time.Hour),
	})
}

func makeAccount(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo) *domain.Account {
	t.Helper()
	hash, err := password.Hash(currentPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	now := time.Now().UTC()
	a := &domain.Account{
		AccountType:     domain.AccountTypeIndividual,
		Email:           fmt.Sprintf("pwchange-%d@example.com", time.Now().UnixNano()),
		Phone:           fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash:    hash,
		Status:          domain.AccountStatusActive,
		PhoneVerifiedAt: &now,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	// Create does not persist verification timestamps; set phone-verified now.
	verified, err := accounts.MarkPhoneVerified(ctx, a.ID, now)
	if err != nil {
		t.Fatalf("verify phone: %v", err)
	}
	return verified
}

func TestChangeConfirmSucceedsAndRevokesOtherSessions(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	sessions := testSessions(t)
	fakeSMS := smsfake.New(slog.Default(), template.NewRegistry(nil))
	otpSvc := otp.NewService(postgres.NewOTPRepo(pool), fakeSMS)
	svc := passwordchange.NewService(accounts, otpSvc, sessions)

	acc := makeAccount(t, ctx, accounts)

	// Two sessions: the caller keeps theirs; the other must be revoked.
	keep, err := sessions.Create(ctx, httptest.NewRecorder(), acc.ID, "1.1.1.1", "keep")
	if err != nil {
		t.Fatalf("create keep session: %v", err)
	}
	other, err := sessions.Create(ctx, httptest.NewRecorder(), acc.ID, "2.2.2.2", "other")
	if err != nil {
		t.Fatalf("create other session: %v", err)
	}

	if _, err := svc.Initiate(ctx, acc.ID); err != nil {
		t.Fatalf("initiate: %v", err)
	}
	code, ok := fakeSMS.LastOTP(sms.E164Phone(acc.Phone))
	if !ok {
		t.Fatal("no OTP sent")
	}

	if err := svc.Confirm(ctx, acc.ID, currentPassword, "newsecret123", code, keep.ID); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	// Password is updated.
	got, err := accounts.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if !password.Verify(got.PasswordHash, "newsecret123") {
		t.Fatal("new password not set")
	}
	// Keep session alive; other revoked.
	if _, err := sessions.Get(ctx, keep.ID); err != nil {
		t.Fatalf("keep session should survive: %v", err)
	}
	if _, err := sessions.Get(ctx, other.ID); err == nil {
		t.Fatal("other session should be revoked")
	}
}

func TestChangeConfirmWrongCurrentPasswordDoesNotConsumeOTP(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	sessions := testSessions(t)
	fakeSMS := smsfake.New(slog.Default(), template.NewRegistry(nil))
	otpSvc := otp.NewService(postgres.NewOTPRepo(pool), fakeSMS)
	svc := passwordchange.NewService(accounts, otpSvc, sessions)

	acc := makeAccount(t, ctx, accounts)
	if _, err := svc.Initiate(ctx, acc.ID); err != nil {
		t.Fatalf("initiate: %v", err)
	}
	code, _ := fakeSMS.LastOTP(sms.E164Phone(acc.Phone))

	// Wrong current password → validation_failed, OTP untouched.
	err := svc.Confirm(ctx, acc.ID, "wrongpassword1", "newsecret123", code, "keep")
	if !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("want validation_failed, got %v", err)
	}

	// The OTP is still usable with the correct current password.
	if err := svc.Confirm(ctx, acc.ID, currentPassword, "newsecret123", code, "keep"); err != nil {
		t.Fatalf("retry with correct password: %v", err)
	}
}
