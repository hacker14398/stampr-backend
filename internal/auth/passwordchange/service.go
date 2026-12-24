// Package passwordchange implements the authenticated password-change flow
// (spec §5.2). It is two-step: Initiate sends an OTP to the account's verified
// phone, then Confirm checks the current password + OTP and sets the new one,
// revoking every other session.
package passwordchange

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// otpService issues and verifies phone OTPs. *otp.Service satisfies it.
type otpService interface {
	Reserve(ctx context.Context, phone string, purpose domain.OTPPurpose) error
	Issue(ctx context.Context, phone string, purpose domain.OTPPurpose, accountID *uuid.UUID) error
	VerifyAndConsume(ctx context.Context, phone string, purpose domain.OTPPurpose, code string, expectAccount *uuid.UUID) (*domain.OTPCode, error)
}

// sessionRevoker revokes every login for an account except one: web sessions
// and mobile token logins (session.Revokers in production). keepID is the
// caller's cookie session id or token login id.
type sessionRevoker interface {
	DeleteOthersForAccount(ctx context.Context, accountID uuid.UUID, keepID string) error
}

// Service runs the authenticated password-change steps.
type Service struct {
	accounts repo.AccountRepo
	otp      otpService
	sessions sessionRevoker
}

// NewService returns an authenticated password-change service.
func NewService(accounts repo.AccountRepo, otpSvc otpService, sessions sessionRevoker) *Service {
	return &Service{accounts: accounts, otp: otpSvc, sessions: sessions}
}

// Initiate sends a password-change OTP to the account's verified phone and
// returns the send time. It is rate limited by the phone's OTP send budget
// (one per 30 s, five per hour; H10), which is per account since phones are
// unique.
func (s *Service) Initiate(ctx context.Context, accountID uuid.UUID) (time.Time, error) {
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil {
		return time.Time{}, err
	}
	if account.PhoneVerifiedAt == nil {
		return time.Time{}, apierr.Forbidden("phone number not verified")
	}
	if err := s.otp.Reserve(ctx, account.Phone, domain.OTPPurposePasswordChange); err != nil {
		return time.Time{}, err
	}
	if err := s.otp.Issue(ctx, account.Phone, domain.OTPPurposePasswordChange, &accountID); err != nil {
		return time.Time{}, err
	}
	return time.Now().UTC(), nil
}

// Confirm verifies the current password and OTP, sets the new password, and
// revokes all other logins for the account, web and mobile (keepSessionID,
// the caller's own login, stays alive).
//
// Order matters: cheap format and current-password checks run before the OTP is
// consumed, so a mistyped field never burns the user's one-time code.
func (s *Service) Confirm(ctx context.Context, accountID uuid.UUID, currentPassword, newPassword, otpCode, keepSessionID string) error {
	if err := password.Validate(newPassword); err != nil {
		return apierr.ValidationFailed(err.Error(), []apierr.FieldDetail{{Field: "new_password", Issue: err.Error()}})
	}

	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil {
		return err
	}

	if !password.Verify(account.PasswordHash, currentPassword) {
		return apierr.ValidationFailed("current password is incorrect",
			[]apierr.FieldDetail{{Field: "current_password", Issue: "does not match"}})
	}

	// Consumes the OTP on success; on failure the OTP service reports the
	// appropriate error (invalid code, too many attempts, etc.). The code must
	// have been issued to this account.
	if _, err := s.otp.VerifyAndConsume(ctx, account.Phone, domain.OTPPurposePasswordChange, otpCode, &accountID); err != nil {
		return err
	}

	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}
	// Targeted write: only password_hash changes (H3).
	if err := s.accounts.UpdatePassword(ctx, accountID, hash); err != nil {
		return err
	}

	return s.sessions.DeleteOthersForAccount(ctx, accountID, keepSessionID)
}
