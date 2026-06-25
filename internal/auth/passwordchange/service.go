// Package passwordchange implements the authenticated password-change flow
// (spec §5.2). It is two-step: Initiate sends an OTP to the account's verified
// phone, then Confirm checks the current password + OTP and sets the new one,
// revoking every other session.
package passwordchange

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// otpService issues and verifies phone OTPs. *otp.Service satisfies it.
type otpService interface {
	Issue(ctx context.Context, phone string, purpose domain.OTPPurpose, accountID *uuid.UUID) error
	Verify(ctx context.Context, phone string, purpose domain.OTPPurpose, code string) error
}

// sessionRevoker revokes every session for an account except one. *session.Store
// satisfies it.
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
// returns the send time.
func (s *Service) Initiate(ctx context.Context, accountID uuid.UUID) (time.Time, error) {
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil {
		return time.Time{}, err
	}
	if account.PhoneVerifiedAt == nil {
		return time.Time{}, apierr.Forbidden("phone number not verified")
	}
	if err := s.otp.Issue(ctx, account.Phone, domain.OTPPurposePasswordChange, &accountID); err != nil {
		return time.Time{}, err
	}
	return time.Now().UTC(), nil
}

// Confirm verifies the current password and OTP, sets the new password, and
// revokes all other sessions for the account (keepSessionID stays alive).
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
	// appropriate error (invalid code, too many attempts, etc.).
	if err := s.otp.Verify(ctx, account.Phone, domain.OTPPurposePasswordChange, otpCode); err != nil {
		return err
	}

	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}
	account.PasswordHash = hash
	if err := s.accounts.Update(ctx, account); err != nil {
		return err
	}

	return s.sessions.DeleteOthersForAccount(ctx, accountID, keepSessionID)
}
