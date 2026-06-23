// Package login authenticates accounts by email + password (spec §5.2). It is
// the counterpart to package signup: signup creates the account, login lets it
// back in. Session creation lives in the HTTP handler, mirroring signup.
package login

import (
	"context"
	"errors"
	"time"

	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// Service authenticates accounts.
type Service struct {
	accounts repo.AccountRepo
}

// NewService returns a login service.
func NewService(accounts repo.AccountRepo) *Service {
	return &Service{accounts: accounts}
}

// Login verifies credentials and returns the account on success.
//
// Wrong email and wrong password return the same generic 401 to avoid account
// enumeration. Status and phone-verification checks run only after the password
// is confirmed, so they leak nothing to an unauthenticated caller.
func (s *Service) Login(ctx context.Context, email, plainPassword string) (*domain.Account, error) {
	account, err := s.accounts.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, apierr.Unauthenticated("invalid email or password")
		}
		return nil, err
	}

	if !password.Verify(account.PasswordHash, plainPassword) {
		return nil, apierr.Unauthenticated("invalid email or password")
	}

	if account.Status != domain.AccountStatusActive {
		return nil, apierr.Forbidden("account is not active")
	}
	if account.PhoneVerifiedAt == nil {
		return nil, apierr.Forbidden("phone number not verified")
	}

	// Best-effort last-login stamp; a failure here must not block a valid login.
	now := time.Now().UTC()
	account.LastLoginAt = &now
	_ = s.accounts.Update(ctx, account)

	return account, nil
}
