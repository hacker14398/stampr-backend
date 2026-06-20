//go:build integration

package otp_test

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/auth/otp"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/notify/template"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
	"github.com/itachi47/stampr-backend/internal/sms"
	"github.com/itachi47/stampr-backend/internal/sms/fake"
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
