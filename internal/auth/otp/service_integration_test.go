//go:build integration

package otp_test

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/sms"
	"github.com/hacker14398/stampr-backend/internal/sms/fake"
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

func TestServiceIssueVerify(t *testing.T) {
	pool := testPool(t)
	otpRepo := postgres.NewOTPRepo(pool)
	smsProvider := fake.New(slog.Default(), template.NewRegistry(nil))
	svc := otp.NewService(otpRepo, smsProvider)
	ctx := context.Background()

	phone := "+919911112233"
	if err := svc.Issue(ctx, phone, domain.OTPPurposeSignup, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	code, ok := smsProvider.LastOTP(sms.E164Phone(phone))
	if !ok || len(code) != 6 {
		t.Fatalf("fake sms did not capture otp: %q", code)
	}
	if err := svc.Verify(ctx, phone, domain.OTPPurposeSignup, code); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := svc.Verify(ctx, phone, domain.OTPPurposeSignup, code); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("reuse: got %v, want not_found", err)
	}
}

// M2: 20 parallel wrong guesses get at most 5 compares between them, and the
// correct code is refused afterwards.
func TestVerifyParallelGuessesCappedAtMaxAttempts(t *testing.T) {
	pool := testPool(t)
	smsProvider := fake.New(slog.Default(), template.NewRegistry(nil))
	svc := otp.NewService(postgres.NewOTPRepo(pool), smsProvider)
	ctx := context.Background()

	phone := "+919911114455"
	if err := svc.Issue(ctx, phone, domain.OTPPurposeSignup, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	code, _ := smsProvider.LastOTP(sms.E164Phone(phone))
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}

	var compared atomic.Int32 // guesses that reached the bcrypt compare
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := svc.Verify(ctx, phone, domain.OTPPurposeSignup, wrong)
			if apierr.Is(err, apierr.CodeValidationFailed) || apierr.Is(err, apierr.CodeConflict) {
				compared.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := compared.Load(); got != 5 {
		t.Fatalf("%d guesses were compared, want exactly 5", got)
	}
	if err := svc.Verify(ctx, phone, domain.OTPPurposeSignup, code); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("correct code after lockout: got %v, want not_found", err)
	}
}

// OTP_TEST_PHONES: an allow-listed phone always gets 123456 and no SMS; other
// phones are unaffected.
func TestTestPhonesGetFixedCodeAndNoSMS(t *testing.T) {
	pool := testPool(t)
	smsProvider := fake.New(slog.Default(), template.NewRegistry(nil))
	testPhone, realPhone := "+919900000101", "+919900000102"
	svc := otp.NewService(postgres.NewOTPRepo(pool), smsProvider).WithTestPhones([]string{testPhone})
	ctx := context.Background()

	if err := svc.Issue(ctx, testPhone, domain.OTPPurposeSignup, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, sent := smsProvider.LastOTP(sms.E164Phone(testPhone)); sent {
		t.Fatal("SMS sent to a test phone")
	}
	if err := svc.Verify(ctx, testPhone, domain.OTPPurposeSignup, "000000"); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := svc.Verify(ctx, testPhone, domain.OTPPurposeSignup, otp.TestCode); err != nil {
		t.Fatalf("test code refused: %v", err)
	}

	if err := svc.Issue(ctx, realPhone, domain.OTPPurposeSignup, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	code, sent := smsProvider.LastOTP(sms.E164Phone(realPhone))
	if !sent {
		t.Fatal("no SMS for a normal phone")
	}
	if code == otp.TestCode {
		// 1 in a million; re-issue rather than flake.
		if err := svc.Issue(ctx, realPhone, domain.OTPPurposeSignup, nil); err != nil {
			t.Fatal(err)
		}
		code, _ = smsProvider.LastOTP(sms.E164Phone(realPhone))
	}
	if code != otp.TestCode {
		if err := svc.Verify(ctx, realPhone, domain.OTPPurposeSignup, otp.TestCode); err == nil {
			t.Fatal("test code accepted for a normal phone")
		}
	}
}
