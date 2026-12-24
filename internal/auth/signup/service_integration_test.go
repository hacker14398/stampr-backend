//go:build integration

package signup_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/consent"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo"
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

func TestSignupAndVerifyPhone(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	accounts := postgres.NewAccountRepo(pool)
	consents := postgres.NewConsentRepo(pool)
	otpRepo := postgres.NewOTPRepo(pool)
	smsProvider := fake.New(slog.Default(), template.NewRegistry(nil))
	otpSvc := otp.NewService(otpRepo, smsProvider)
	svc := signup.NewService(accounts, accounts, otpSvc)

	phone := fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000)
	email := fmt.Sprintf("signup-%d@example.com", time.Now().UnixNano())

	fullName := "  Asha Rani Verma "
	result, err := svc.Signup(ctx, signup.Input{
		AccountType:   domain.AccountTypeIndividual,
		Email:         email,
		Phone:         phone,
		PlainPassword: "secret12",
		FullName:      &fullName,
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

	account, err := svc.VerifyPhoneOTP(ctx, phone, code, &result.AccountID)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if account.PhoneVerifiedAt == nil {
		t.Fatal("phone not verified")
	}
	if account.FullName == nil || *account.FullName != "Asha Rani Verma" || account.DisplayName() != "Asha" {
		t.Fatalf("full name stored as %v, display name %q", account.FullName, account.DisplayName())
	}

	rows, err := consents.ListByAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("list consents: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("consent count: %d", len(rows))
	}
}

// flakySMS wraps the fake provider; while failing is set every send errors,
// like an SMS gateway outage.
type flakySMS struct {
	*fake.Provider
	failing atomic.Bool
	sends   atomic.Int32
}

func (f *flakySMS) SendOTP(ctx context.Context, phone sms.E164Phone, code string, key template.Key) (sms.MessageID, error) {
	if f.failing.Load() {
		return "", errors.New("gateway down")
	}
	f.sends.Add(1)
	return f.Provider.SendOTP(ctx, phone, code, key)
}

type harness struct {
	svc      *signup.Service
	accounts *postgres.AccountRepo
	sms      *flakySMS
	mr       *miniredis.Miniredis
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := testPool(t)
	accounts := postgres.NewAccountRepo(pool)
	smsProvider := &flakySMS{Provider: fake.New(slog.Default(), template.NewRegistry(nil))}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	budget := ratelimit.NewSendBudget(rdb, "test:otp-send:", otp.ResendCooldown, otp.MaxSendsPerHour, time.Hour)
	otpSvc := otp.NewService(postgres.NewOTPRepo(pool), smsProvider).WithSendBudget(budget)
	return &harness{svc: signup.NewService(accounts, accounts, otpSvc), accounts: accounts, sms: smsProvider, mr: mr}
}

func uniquePhone() string {
	return fmt.Sprintf("+9197%08d", time.Now().UnixNano()%1_0000_0000)
}

func uniqueEmail(prefix string) string {
	return fmt.Sprintf("%s-%d@example.com", prefix, time.Now().UnixNano())
}

func signupInput(email, phone string) signup.Input {
	name := "Test Person"
	return signup.Input{
		AccountType:   domain.AccountTypeIndividual,
		Email:         email,
		Phone:         phone,
		PlainPassword: "secret12",
		FullName:      &name,
		Consents: []signup.ConsentInput{
			{Type: domain.ConsentTypeProcessing, Version: consent.VersionV1, Granted: true},
			{Type: domain.ConsentTypeEmbassySharing, Version: consent.VersionV1, Granted: true},
		},
	}
}

// H5: the SMS fails after the account is committed; retrying signup replaces
// the unverified account and a fresh code verifies.
func TestSignupRetryAfterSMSFailureReissuesOTP(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	email, phone := uniqueEmail("retry"), uniquePhone()

	h.sms.failing.Store(true)
	if _, err := h.svc.Signup(ctx, signupInput(email, phone)); err == nil {
		t.Fatal("expected signup to report the SMS failure")
	}
	first, err := h.accounts.GetByEmail(ctx, email)
	if err != nil || first.PhoneVerifiedAt != nil {
		t.Fatalf("unverified account should exist after failed SMS: %v %+v", err, first)
	}

	h.sms.failing.Store(false)
	h.mr.FastForward(otp.ResendCooldown + time.Second)
	res, err := h.svc.Signup(ctx, signupInput(email, phone))
	if err != nil {
		t.Fatalf("retry signup: %v", err)
	}
	if !res.Replaced || res.AccountID == first.ID {
		t.Fatalf("retry should replace the unverified account: %+v", res)
	}
	if _, err := h.accounts.GetByID(ctx, first.ID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("old unverified account should be gone: %v", err)
	}

	code, ok := h.sms.LastOTP(sms.E164Phone(phone))
	if !ok {
		t.Fatal("no OTP after retry")
	}
	acc, err := h.svc.VerifyPhoneOTP(ctx, phone, code, &res.AccountID)
	if err != nil || acc.ID != res.AccountID || acc.PhoneVerifiedAt == nil {
		t.Fatalf("verify after retry: %v %+v", err, acc)
	}
}

// H5: someone who signs up with the victim's email (and their own phone) but
// never verifies cannot stop the victim from registering.
func TestSignupUnverifiedSquatterCannotBlockOwner(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	email := uniqueEmail("victim")

	squat, err := h.svc.Signup(ctx, signupInput(email, uniquePhone()))
	if err != nil {
		t.Fatalf("squatter signup: %v", err)
	}
	owner, err := h.svc.Signup(ctx, signupInput(email, uniquePhone()))
	if err != nil {
		t.Fatalf("owner signup should succeed over an unverified squatter: %v", err)
	}
	if !owner.Replaced {
		t.Fatal("owner signup should report the replacement")
	}
	if _, err := h.accounts.GetByID(ctx, squat.AccountID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("squatter account should be gone: %v", err)
	}
}

// Once the phone is verified the email and phone are taken.
func TestSignupVerifiedAccountConflicts(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	email, phone := uniqueEmail("taken"), uniquePhone()

	res, err := h.svc.Signup(ctx, signupInput(email, phone))
	if err != nil {
		t.Fatal(err)
	}
	code, _ := h.sms.LastOTP(sms.E164Phone(phone))
	if _, err := h.svc.VerifyPhoneOTP(ctx, phone, code, &res.AccountID); err != nil {
		t.Fatal(err)
	}

	for name, in := range map[string]signup.Input{
		"same email": signupInput(email, uniquePhone()),
		"same phone": signupInput(uniqueEmail("other"), phone),
	} {
		if _, err := h.svc.Signup(ctx, in); !apierr.Is(err, apierr.CodeConflict) {
			t.Errorf("%s: got %v, want conflict", name, err)
		}
	}
}

// A code issued for somebody else's signup (they re-used this phone) cannot
// verify into their account from the original browser.
func TestVerifyRejectsCodeFromAnotherSignup(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	phone := uniquePhone()

	victim, err := h.svc.Signup(ctx, signupInput(uniqueEmail("v"), phone))
	if err != nil {
		t.Fatal(err)
	}
	h.mr.FastForward(otp.ResendCooldown + time.Second)
	if _, err := h.svc.Signup(ctx, signupInput(uniqueEmail("attacker"), phone)); err != nil {
		t.Fatalf("attacker signup: %v", err)
	}
	code, _ := h.sms.LastOTP(sms.E164Phone(phone))

	if _, err := h.svc.VerifyPhoneOTP(ctx, phone, code, &victim.AccountID); !errors.Is(err, otp.ErrAccountMismatch) {
		t.Fatalf("got %v, want ErrAccountMismatch", err)
	}
}

func TestResendOTP(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	t.Run("unknown phone gets the same answer and no SMS", func(t *testing.T) {
		before := h.sms.sends.Load()
		res, err := h.svc.ResendOTP(ctx, uniquePhone(), domain.OTPPurposeSignup)
		if err != nil {
			t.Fatalf("resend: %v", err)
		}
		if got := res.ResendAvailableAt.Sub(res.OTPSentAt); got != otp.ResendCooldown {
			t.Fatalf("resend_available_at - otp_sent_at = %v", got)
		}
		if h.sms.sends.Load() != before {
			t.Fatal("SMS sent for an unknown phone")
		}
	})

	t.Run("unverified account gets a new code, cooldown and hourly cap", func(t *testing.T) {
		phone := uniquePhone()
		res, err := h.svc.Signup(ctx, signupInput(uniqueEmail("resend"), phone))
		if err != nil {
			t.Fatal(err)
		}
		sendsAfterSignup := h.sms.sends.Load()

		// Inside the 30 s cooldown started by signup.
		_, err = h.svc.ResendOTP(ctx, phone, domain.OTPPurposeSignup)
		var apiErr *apierr.Error
		if !errors.As(err, &apiErr) || apiErr.Code != apierr.CodeRateLimited {
			t.Fatalf("resend inside cooldown: got %v, want rate_limited", err)
		}
		if apiErr.RetryAfter <= 0 || apiErr.RetryAfter > otp.ResendCooldown {
			t.Fatalf("retry after %v, want (0, 30s]", apiErr.RetryAfter)
		}

		// Signup used 1 of 5 sends this hour; 4 more resends are allowed.
		for i := range otp.MaxSendsPerHour - 1 {
			h.mr.FastForward(otp.ResendCooldown + time.Second)
			if _, err := h.svc.ResendOTP(ctx, phone, domain.OTPPurposeSignup); err != nil {
				t.Fatalf("resend %d: %v", i+1, err)
			}
		}
		if got := h.sms.sends.Load() - sendsAfterSignup; got != otp.MaxSendsPerHour-1 {
			t.Fatalf("resends delivered %d SMS, want %d", got, otp.MaxSendsPerHour-1)
		}
		code, _ := h.sms.LastOTP(sms.E164Phone(phone))
		h.mr.FastForward(otp.ResendCooldown + time.Second)
		if _, err := h.svc.ResendOTP(ctx, phone, domain.OTPPurposeSignup); !apierr.Is(err, apierr.CodeRateLimited) {
			t.Fatalf("6th send in an hour: got %v, want rate_limited", err)
		}

		if _, err := h.svc.VerifyPhoneOTP(ctx, phone, code, &res.AccountID); err != nil {
			t.Fatalf("latest resent code should verify: %v", err)
		}
	})

	t.Run("password_change purpose is refused", func(t *testing.T) {
		if _, err := h.svc.ResendOTP(ctx, uniquePhone(), domain.OTPPurposePasswordChange); !apierr.Is(err, apierr.CodeValidationFailed) {
			t.Fatalf("got %v, want validation_failed", err)
		}
	})
}
