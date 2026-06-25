package login_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/itachi47/stampr-backend/internal/auth/login"
	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/ratelimit"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// fakeAccounts is an in-memory repo.AccountRepo keyed by email.
type fakeAccounts struct {
	byEmail map[string]*domain.Account
	updates int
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
		return a, nil
	}
	return nil, repo.ErrNotFound
}
func (f *fakeAccounts) Update(context.Context, *domain.Account) error {
	f.updates++
	return nil
}

func newService(t *testing.T, accounts repo.AccountRepo) *login.Service {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	lim := ratelimit.NewFailureLimiter(rdb, "ratelimit:login:fail:", login.MaxFailures, login.Window)
	return login.NewService(accounts, lim)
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
	// the counter so we never reach the lockout threshold.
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

func TestLoginDifferentIPNotLocked(t *testing.T) {
	ctx := context.Background()
	const email = "carol@example.com"
	accounts := &fakeAccounts{byEmail: map[string]*domain.Account{
		email: activeAccount(t, email, "supersecret123"),
	}}
	svc := newService(t, accounts)

	for i := 0; i < login.MaxFailures; i++ {
		_, _ = svc.Login(ctx, email, "wrong-password", "1.1.1.1")
	}
	// Same email from a different IP keys a separate counter.
	if _, err := svc.Login(ctx, email, "supersecret123", "2.2.2.2"); err != nil {
		t.Fatalf("login from fresh IP should succeed, got %v", err)
	}
}
