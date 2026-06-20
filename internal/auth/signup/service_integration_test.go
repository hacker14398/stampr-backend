//go:build integration

package signup_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/auth/otp"
	"github.com/itachi47/stampr-backend/internal/auth/signup"
	"github.com/itachi47/stampr-backend/internal/consent"
	"github.com/itachi47/stampr-backend/internal/domain"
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

func TestSignupAndVerifyPhone(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	accounts := postgres.NewAccountRepo(pool)
	consents := postgres.NewConsentRepo(pool)
	otpRepo := postgres.NewOTPRepo(pool)
	smsProvider := fake.New(slog.Default(), template.NewRegistry(nil))
	otpSvc := otp.NewService(otpRepo, smsProvider)
	svc := signup.NewService(accounts, consents, otpSvc)

	phone := fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000)
	email := fmt.Sprintf("signup-%d@example.com", time.Now().UnixNano())

	result, err := svc.Signup(ctx, signup.Input{
		AccountType:   domain.AccountTypeIndividual,
		Email:         email,
		Phone:         phone,
		PlainPassword: "secret12",
		Consents: []signup.ConsentInput{
			{Type: domain.ConsentTypeProcessing, Version: consent.VersionV1, Granted: true},
			{Type: domain.ConsentTypeEmbassySharing, Version: consent.VersionV1, Granted: true},
			{Type: domain.ConsentTypeMarketingEmail, Version: consent.VersionV1, Granted: false},
		},
		IPAddress: "127.0.0.1",
		UserAgent: "test",
	})
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if result.AccountID.String() == "" {
		t.Fatal("missing account id")
	}

	code, ok := smsProvider.LastOTP(sms.E164Phone(phone))
	if !ok {
		t.Fatal("otp not sent")
	}

	account, err := svc.VerifyPhoneOTP(ctx, phone, code)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if account.PhoneVerifiedAt == nil {
		t.Fatal("phone not verified")
	}

	rows, err := consents.ListByAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("list consents: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("consent count: %d", len(rows))
	}
}
