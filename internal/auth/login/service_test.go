package login_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/login"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// fakeAccounts is an in-memory repo.AccountRepo keyed by email. It records
// which writes login makes so the test can prove only last_login_at changes.
type fakeAccounts struct {
	byEmail       map[string]*domain.Account
	lastLoginSets int
	otherWrites   int
}

func (f *fakeAccounts) Create(context.Context, *domain.Account) error { return nil }
func (f *fakeAccounts) GetByID(context.Context, uuid.UUID) (*domain.Account, error) {
	return nil, repo.ErrNotFound
}
func (f *fakeAccounts) GetByPhone(context.Context, string) (*domain.Account, error) {
	return nil, repo.ErrNotFound
}
func (f *fakeAccounts) GetByEmail(_ context.Context, email string) (*domain.Account, error) {
	if a, ok := f.byEmail[email]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, repo.ErrNotFound
}
func (f *fakeAccounts) TouchLastLogin(context.Context, uuid.UUID, time.Time) error {
	f.lastLoginSets++
	return nil
}
func (f *fakeAccounts) UpdatePassword(context.Context, uuid.UUID, string) error {
	f.otherWrites++
	return nil
}
func (f *fakeAccounts) MarkPhoneVerified(context.Context, uuid.UUID, time.Time) (*domain.Account, error) {
	f.otherWrites++
	return nil, nil
}
func (f *fakeAccounts) UpdateEmail(context.Context, uuid.UUID, string, time.Time) error {
	f.otherWrites++
	return nil
}
func (f *fakeAccounts) UpdateFullName(context.Context, uuid.UUID, *string) error {
	f.otherWrites++
	return nil
}
func (f *fakeAccounts) UpdateBusinessAddress(context.Context, uuid.UUID, map[string]any) error {
	f.otherWrites++
	return nil
}

func newService(t *testing.T, accounts repo.AccountRepo) *login.Service {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return login.NewService(accounts,
		ratelimit.NewFailureLimiter(rdb, "ratelimit:login:fail:", login.MaxFailures, login.Window),
		ratelimit.NewFailureLimiter(rdb, "ratelimit:login:email:", login.MaxFailures, login.Window),
	)
}

func activeAccount(t *testing.T, email, plain string) *domain.Account {
	t.Helper()
	hash, err := password.Hash(plain)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	now := time.Now().UTC()
	return &domain.Account{
		ID:              uuid.New(),
		AccountType:     domain.AccountTypeIndividual,
		Email:           email,
		PasswordHash:    hash,
		Status:          domain.AccountStatusActive,
		PhoneVerifiedAt: &now,
	}
}

func TestLoginLocksOutAfterMaxFailures(t *testing.T) {
	ctx := context.Background()
	const email, ip = "alice@example.com", "1.2.3.4"
	accounts := &fakeAccounts{byEmail: map[string]*domain.Account{
		email: activeAccount(t, email, "supersecret123"),
	}}
	svc := newService(t, accounts)

	// MaxFailures wrong-password attempts each return 401.
	for i := 0; i < login.MaxFailures; i++ {
		_, err := svc.Login(ctx, email, "wrong-password", ip)
		if !apierr.Is(err, apierr.CodeUnauthenticated) {
			t.Fatalf("attempt %d: want unauthenticated, got %v", i, err)
		}
	}

	// The next attempt is locked out — even the correct password is refused.
	_, err := svc.Login(ctx, email, "supersecret123", ip)
	if !apierr.Is(err, apierr.CodeRateLimited) {
		t.Fatalf("want rate_limited after lockout, got %v", err)
	}
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) && apiErr.RetryAfter <= 0 {
		t.Fatalf("want positive Retry-After, got %v", apiErr.RetryAfter)
	}
}

func TestLoginSuccessResetsCounter(t *testing.T) {
	ctx := context.Background()
	const email, ip = "bob@example.com", "5.6.7.8"
	accounts := &fakeAccounts{byEmail: map[string]*domain.Account{
		email: activeAccount(t, email, "supersecret123"),
	}}
	svc := newService(t, accounts)

	// A few failures, then a success, then more failures: the success resets
	// both counters so we never reach the lockout threshold.
	for i := 0; i < login.MaxFailures-1; i++ {
		if _, err := svc.Login(ctx, email, "wrong-password", ip); !apierr.Is(err, apierr.CodeUnauthenticated) {
			t.Fatalf("pre-success attempt %d: %v", i, err)
		}
	}
	if _, err := svc.Login(ctx, email, "supersecret123", ip); err != nil {
		t.Fatalf("success login: %v", err)
	}
	for i := 0; i < login.MaxFailures-1; i++ {
		if _, err := svc.Login(ctx, email, "wrong-password", ip); !apierr.Is(err, apierr.CodeUnauthenticated) {
			t.Fatalf("post-success attempt %d: want unauthenticated, got %v", i, err)
		}
	}
}

// H4: rotating the client IP (as a forged X-Forwarded-For used to allow) must
// not buy more guesses — the per-account counter locks after 5 failures from
// anywhere.
func TestLoginLocksAccountAcrossIPs(t *testing.T) {
	ctx := context.Background()
	const email = "carol@example.com"
	accounts := &fakeAccounts{byEmail: map[string]*domain.Account{
		email: activeAccount(t, email, "supersecret123"),
	}}
	svc := newService(t, accounts)

	for i := 0; i < login.MaxFailures; i++ {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		if _, err := svc.Login(ctx, email, "wrong-password", ip); !apierr.Is(err, apierr.CodeUnauthenticated) {
			t.Fatalf("attempt %d from %s: want unauthenticated, got %v", i, ip, err)
		}
	}
	// A fresh IP with the right password is still locked out.
	_, err := svc.Login(ctx, email, "supersecret123", "192.0.2.77")
	if !apierr.Is(err, apierr.CodeRateLimited) {
		t.Fatalf("want rate_limited from a fresh IP after 5 failures, got %v", err)
	}
	// Case and whitespace variants share the counter.
	if _, err := svc.Login(ctx, "  CAROL@example.com ", "supersecret123", "192.0.2.78"); !apierr.Is(err, apierr.CodeRateLimited) {
		t.Fatalf("want rate_limited for an email variant, got %v", err)
	}
}

// Unknown emails lock exactly like real ones, so lockout behaviour cannot be
// used to discover which emails are registered.
func TestLoginUnknownEmailLocksLikeRealOne(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeAccounts{byEmail: map[string]*domain.Account{}})

	for i := 0; i < login.MaxFailures; i++ {
		if _, err := svc.Login(ctx, "ghost@example.com", "whatever1", fmt.Sprintf("10.1.0.%d", i)); !apierr.Is(err, apierr.CodeUnauthenticated) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := svc.Login(ctx, "ghost@example.com", "whatever1", "10.9.9.9"); !apierr.Is(err, apierr.CodeRateLimited) {
		t.Fatalf("want rate_limited, got %v", err)
	}
}

// M4: an unknown email costs a bcrypt comparison too, so timing does not
// reveal whether the email exists.
func TestLoginUnknownEmailTakesBcryptTime(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeAccounts{byEmail: map[string]*domain.Account{}})
	password.VerifyDummy("warm-up-1") // build the dummy hash outside the timed call

	start := time.Now()
	_, _ = svc.Login(ctx, "nobody@example.com", "whatever1", "1.1.1.1")
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("unknown-email login took %v; want a full bcrypt comparison (cost 12)", elapsed)
	}
}

// H3: a successful login writes only last_login_at.
func TestLoginWritesOnlyLastLogin(t *testing.T) {
	ctx := context.Background()
	const email = "dave@example.com"
	accounts := &fakeAccounts{byEmail: map[string]*domain.Account{
		email: activeAccount(t, email, "supersecret123"),
	}}
	svc := newService(t, accounts)

	got, err := svc.Login(ctx, email, "supersecret123", "1.2.3.4")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if accounts.lastLoginSets != 1 || accounts.otherWrites != 0 {
		t.Fatalf("writes: last_login=%d other=%d; want exactly one last_login write", accounts.lastLoginSets, accounts.otherWrites)
	}
	if got.LastLoginAt == nil {
		t.Fatal("returned account has no LastLoginAt")
	}
}
