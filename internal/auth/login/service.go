// Package login authenticates accounts by email + password (spec §5.2). It is
// the counterpart to package signup: signup creates the account, login lets it
// back in. Session creation lives in the HTTP handler, mirroring signup.
package login

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// Login throttling policy (spec §9.2, §5.2): 5 failed attempts in a 15-minute
// window lock the account for the rest of the window. Two counters run side by
// side (H4):
//   - per email+IP, the original spec §5.2 key;
//   - per email alone, so rotating the client IP (or forging X-Forwarded-For)
//     cannot buy more guesses against one account.
//
// The second counter is keyed by the normalised email rather than the account
// id so unknown emails lock exactly like real ones (no enumeration).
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
	perIP    failureLimiter // key: email|ip
	perEmail failureLimiter // key: email
}

// NewService returns a login service. perIP counts failures per email+IP and
// perEmail per email across all IPs; both use MaxFailures within Window.
func NewService(accounts repo.AccountRepo, perIP, perEmail failureLimiter) *Service {
	return &Service{accounts: accounts, perIP: perIP, perEmail: perEmail}
}

// Login verifies credentials and returns the account on success.
//
// Wrong email and wrong password return the same generic 401, and an unknown
// email still runs a bcrypt comparison so the response time matches (M4).
// Status and phone-verification checks run only after the password is
// confirmed, so they leak nothing to an unauthenticated caller.
//
// The throttle counters are best-effort: a Redis hiccup must never block an
// otherwise valid login (session creation needs Redis anyway and will surface
// a real outage).
func (s *Service) Login(ctx context.Context, email, plainPassword, ip string) (*domain.Account, error) {
	emailKey := normalizeEmail(email)
	ipKey := emailKey + "|" + ip

	if retry, locked := s.locked(ctx, ipKey, emailKey); locked {
		return nil, apierr.RateLimited("too many login attempts; try again later", retry)
	}

	account, err := s.accounts.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			password.VerifyDummy(plainPassword)
			s.recordFailure(ctx, ipKey, emailKey)
			return nil, apierr.Unauthenticated("invalid email or password")
		}
		return nil, err
	}

	if !password.Verify(account.PasswordHash, plainPassword) {
		s.recordFailure(ctx, ipKey, emailKey)
		return nil, apierr.Unauthenticated("invalid email or password")
	}

	if account.Status != domain.AccountStatusActive {
		return nil, apierr.Forbidden("account is not active")
	}
	if account.PhoneVerifiedAt == nil {
		return nil, apierr.Forbidden("phone number not verified")
	}

	// Valid credentials: clear both failure counters (spec: the lockout counter
	// resets on successful login).
	_ = s.perIP.Reset(ctx, ipKey)
	_ = s.perEmail.Reset(ctx, emailKey)

	// Best-effort last-login stamp. A targeted write: the account was read
	// before ~250 ms of bcrypt, so writing the whole row back could undo a
	// password reset that landed in between (H3).
	now := time.Now().UTC()
	if err := s.accounts.TouchLastLogin(ctx, account.ID, now); err == nil {
		account.LastLoginAt = &now
	}

	return account, nil
}

// locked reports whether either counter is tripped, with the longer wait.
func (s *Service) locked(ctx context.Context, ipKey, emailKey string) (time.Duration, bool) {
	var (
		retry  time.Duration
		locked bool
	)
	for _, c := range []struct {
		lim failureLimiter
		key string
	}{{s.perIP, ipKey}, {s.perEmail, emailKey}} {
		dec, err := c.lim.Check(ctx, c.key)
		if err != nil || !dec.Locked {
			continue
		}
		locked = true
		if dec.RetryAfter > retry {
			retry = dec.RetryAfter
		}
	}
	return retry, locked
}

func (s *Service) recordFailure(ctx context.Context, ipKey, emailKey string) {
	_ = s.perIP.RecordFailure(ctx, ipKey)
	_ = s.perEmail.RecordFailure(ctx, emailKey)
}

// normalizeEmail lower-cases and trims so case/whitespace variants share a
// counter.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
