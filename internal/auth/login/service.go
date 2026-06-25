// Package login authenticates accounts by email + password (spec §5.2). It is
// the counterpart to package signup: signup creates the account, login lets it
// back in. Session creation lives in the HTTP handler, mirroring signup.
package login

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/ratelimit"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// Login throttling policy (spec §5.2): 5 failed attempts per 15-minute window
// per email+IP, then a 15-minute lockout.
const (
	MaxFailures = 5
	Window      = 15 * time.Minute
)

// failureLimiter throttles repeated failed logins. *ratelimit.FailureLimiter
// satisfies it; tests inject a fake.
type failureLimiter interface {
	Check(ctx context.Context, id string) (ratelimit.Decision, error)
	RecordFailure(ctx context.Context, id string) error
	Reset(ctx context.Context, id string) error
}

// Service authenticates accounts.
type Service struct {
	accounts repo.AccountRepo
	limiter  failureLimiter
}

// NewService returns a login service.
func NewService(accounts repo.AccountRepo, limiter failureLimiter) *Service {
	return &Service{accounts: accounts, limiter: limiter}
}

// Login verifies credentials and returns the account on success.
//
// Wrong email and wrong password return the same generic 401 to avoid account
// enumeration. Status and phone-verification checks run only after the password
// is confirmed, so they leak nothing to an unauthenticated caller.
//
// Credential failures (unknown email, wrong password) are counted per email+IP;
// after MaxFailures within Window the caller is locked out for the rest of the
// window with a 429. The throttle counter is best-effort: a Redis hiccup on it
// must never block an otherwise valid login (session creation needs Redis
// anyway and will surface a real outage).
func (s *Service) Login(ctx context.Context, email, plainPassword, ip string) (*domain.Account, error) {
	id := limiterID(email, ip)

	if dec, err := s.limiter.Check(ctx, id); err == nil && dec.Locked {
		return nil, apierr.RateLimited("too many login attempts; try again later", dec.RetryAfter)
	}

	account, err := s.accounts.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			_ = s.limiter.RecordFailure(ctx, id)
			return nil, apierr.Unauthenticated("invalid email or password")
		}
		return nil, err
	}

	if !password.Verify(account.PasswordHash, plainPassword) {
		_ = s.limiter.RecordFailure(ctx, id)
		return nil, apierr.Unauthenticated("invalid email or password")
	}

	if account.Status != domain.AccountStatusActive {
		return nil, apierr.Forbidden("account is not active")
	}
	if account.PhoneVerifiedAt == nil {
		return nil, apierr.Forbidden("phone number not verified")
	}

	// Valid credentials: clear the failure counter.
	_ = s.limiter.Reset(ctx, id)

	// Best-effort last-login stamp; a failure here must not block a valid login.
	now := time.Now().UTC()
	account.LastLoginAt = &now
	_ = s.accounts.Update(ctx, account)

	return account, nil
}

// limiterID is the throttle key: normalized email + client IP. Email is
// lower-cased and trimmed so case/whitespace variants share a counter.
func limiterID(email, ip string) string {
	return strings.ToLower(strings.TrimSpace(email)) + "|" + ip
}
