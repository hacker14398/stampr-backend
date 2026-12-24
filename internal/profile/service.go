// Package profile implements the authenticated account-self-service edits
// behind PATCH /api/v1/me (spec §5.3): changing the account email (verify
// before switch), the full name, and the business address. Security-sensitive fields
// (phone, password) are handled by dedicated flows, not here.
package profile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/email"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

// TokenTTL is how long an email-change verification token stays valid.
const TokenTTL = 30 * time.Minute

// Service runs the PATCH /me edits.
type Service struct {
	accounts repo.AccountRepo
	tokens   repo.EmailVerificationTokenRepo
	mailer   email.Provider
	from     email.Address
	links    weblink.Builder
}

// NewService returns a profile service. links builds the verification link
// ({WEB_BASE_URL}/verify-email?token=…) mailed on an email change.
func NewService(accounts repo.AccountRepo, tokens repo.EmailVerificationTokenRepo, mailer email.Provider, from email.Address, links weblink.Builder) *Service {
	return &Service{accounts: accounts, tokens: tokens, mailer: mailer, from: from, links: links}
}

// UpdateInput carries the optional PATCH fields. Email, when non-nil, requests
// an email change (verify-before-switch). SetFullName and SetBusinessAddress
// distinguish an omitted field from one explicitly set; a nil FullName with
// SetFullName clears the name (business accounts only).
type UpdateInput struct {
	Email              *string
	FullName           *string
	SetFullName        bool
	BusinessAddress    map[string]any
	SetBusinessAddress bool
}

// UpdateResult reports the post-update account plus whether an email change is
// awaiting verification on a new address: the one this update started, or one
// started earlier and not yet confirmed or expired.
type UpdateResult struct {
	Account            *domain.Account
	EmailChangePending bool
	PendingEmail       string
}

// Update applies the requested edits. Email changes do not take effect until the
// user confirms via ConfirmEmailChange; everything else is persisted inline.
// All inputs are validated before any side effect so a rejected field never
// leaves a partial change or sends a stray verification email.
func (s *Service) Update(ctx context.Context, accountID uuid.UUID, in UpdateInput) (*UpdateResult, error) {
	account, err := s.accounts.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}

	// Resolve the email change (if any) up front, without mutating anything.
	var newEmail string
	emailChanges := false
	if in.Email != nil {
		newEmail = strings.ToLower(strings.TrimSpace(*in.Email))
		if newEmail == "" {
			return nil, apierr.ValidationFailed("email must not be empty", []apierr.FieldDetail{{Field: "email", Issue: "required"}})
		}
		// A no-op change (same address) is silently ignored rather than mailing a token.
		if !strings.EqualFold(newEmail, account.Email) {
			emailChanges = true
			if err := s.assertEmailAvailable(ctx, newEmail, account.ID); err != nil {
				return nil, err
			}
		}
	}

	// Without an email edit, report the change already pending (if any). Read
	// before any write so a failed lookup leaves nothing half-applied.
	var pending string
	if !emailChanges {
		if pending, err = s.PendingEmailChange(ctx, account.ID); err != nil {
			return nil, err
		}
	}

	// Validate the business-address edit before applying it.
	if in.SetBusinessAddress && account.AccountType != domain.AccountTypeBusiness {
		return nil, apierr.ValidationFailed(
			"business_address can only be set on business accounts",
			[]apierr.FieldDetail{{Field: "business_address", Issue: "not allowed for individual accounts"}})
	}

	// Validate the full-name edit (same rules as signup) before applying it.
	var fullName *string
	if in.SetFullName {
		if fullName, err = resolveFullName(account.AccountType, in.FullName); err != nil {
			return nil, err
		}
	}

	// Targeted write: only full_name changes.
	if in.SetFullName {
		if err := s.accounts.UpdateFullName(ctx, account.ID, fullName); err != nil {
			return nil, err
		}
		account.FullName = fullName
	}

	// Apply the business-address edit (persisted immediately). Targeted write:
	// only business_address changes, never fields read above (H3).
	if in.SetBusinessAddress {
		if err := s.accounts.UpdateBusinessAddress(ctx, account.ID, in.BusinessAddress); err != nil {
			return nil, mapUpdateErr(err)
		}
		account.BusinessAddress = in.BusinessAddress
	}

	res := &UpdateResult{Account: account, EmailChangePending: pending != "", PendingEmail: pending}

	// Start the email change last: mail a token to the NEW address; the account
	// email stays put until ConfirmEmailChange runs.
	if emailChanges {
		if err := s.startEmailChange(ctx, account, newEmail); err != nil {
			return nil, err
		}
		res.EmailChangePending = true
		res.PendingEmail = newEmail
	}

	return res, nil
}

// PendingEmailChange returns the address awaiting verification, or "" when no
// email change is pending (no unused, unexpired token for the account).
func (s *Service) PendingEmailChange(ctx context.Context, accountID uuid.UUID) (string, error) {
	row, err := s.tokens.GetActiveForAccount(ctx, accountID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return row.NewEmail, nil
}

// ConfirmEmailChange validates the token, switches the account email, marks it
// verified, and consumes the token. The token must belong to accountID (the
// authenticated caller), otherwise it is treated as invalid.
func (s *Service) ConfirmEmailChange(ctx context.Context, accountID uuid.UUID, token string) (*domain.Account, error) {
	row, err := s.tokens.GetActiveByHash(ctx, hashToken(token))
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, apierr.ValidationFailed("invalid or expired token", nil)
		}
		return nil, err
	}
	if row.AccountID != accountID {
		// Don't reveal that a token exists for another account.
		return nil, apierr.ValidationFailed("invalid or expired token", nil)
	}

	account, err := s.accounts.GetByID(ctx, row.AccountID)
	if err != nil {
		return nil, err
	}

	// Re-check availability: the address may have been taken between request and
	// confirm.
	if err := s.assertEmailAvailable(ctx, row.NewEmail, account.ID); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := s.accounts.UpdateEmail(ctx, account.ID, row.NewEmail, now); err != nil {
		return nil, mapUpdateErr(err)
	}
	account.Email = row.NewEmail
	account.EmailVerifiedAt = &now

	if err := s.tokens.Consume(ctx, row.ID, now); err != nil {
		return nil, err
	}
	return account, nil
}

// assertEmailAvailable returns conflict when email is registered to a different
// account. The own account holding it is not a conflict.
func (s *Service) assertEmailAvailable(ctx context.Context, emailAddr string, accountID uuid.UUID) error {
	existing, err := s.accounts.GetByEmail(ctx, emailAddr)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		return err
	}
	if existing.ID != accountID {
		return apierr.Conflict("email already in use")
	}
	return nil
}

// resolveFullName applies the PATCH /me rule for full_name: the signup rules
// (trimmed, 1-100 characters), and a null or blank value clears it, which only
// business accounts may do.
func resolveFullName(t domain.AccountType, in *string) (*string, error) {
	if in == nil || strings.TrimSpace(*in) == "" {
		if t == domain.AccountTypeIndividual {
			return nil, apierr.ValidationFailed("full_name cannot be cleared for individual accounts",
				[]apierr.FieldDetail{{Field: "full_name", Issue: "is required for individual accounts"}})
		}
		return nil, nil
	}
	name, err := domain.NormalizeFullName(*in)
	if err != nil {
		return nil, apierr.ValidationFailed("full_name "+err.Error(),
			[]apierr.FieldDetail{{Field: "full_name", Issue: err.Error()}})
	}
	return &name, nil
}

// startEmailChange invalidates any prior pending change, stores a fresh token,
// and mails the verification link to the new address.
func (s *Service) startEmailChange(ctx context.Context, account *domain.Account, newEmail string) error {
	accountID := account.ID
	token, hash, err := generateToken()
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if err := s.tokens.InvalidateForAccount(ctx, accountID, now); err != nil {
		return err
	}
	row := &domain.EmailVerificationToken{
		AccountID: accountID,
		NewEmail:  newEmail,
		TokenHash: hash,
		ExpiresAt: now.Add(TokenTTL),
	}
	if err := s.tokens.Create(ctx, row); err != nil {
		return err
	}

	msg := email.Message{
		Subject: "Verify your new email address",
		Text: fmt.Sprintf(
			"Hi %s,\n\nOpen this link to confirm this address for your account:\n\n"+
				"%s\n\nThe link expires in %d minutes. Until you open it, your account keeps "+
				"using your current email address. If you did not ask for this change, you can ignore this email.\n",
			account.DisplayName(), s.links.VerifyEmail(token), int(TokenTTL.Minutes()),
		),
	}
	if err := s.mailer.Send(ctx, s.from, email.Address(newEmail), msg); err != nil {
		// The link never went out: retire the token so GET /me does not report a
		// pending change the user cannot confirm. Best effort, and not tied to a
		// request context that may already be cancelled.
		if ierr := s.tokens.InvalidateForAccount(context.WithoutCancel(ctx), accountID, time.Now().UTC()); ierr != nil {
			return errors.Join(err, fmt.Errorf("retire unsent email-change token: %w", ierr))
		}
		return err
	}
	return nil
}

// mapUpdateErr turns a duplicate-email conflict from the account update into a
// clear message; other errors pass through.
func mapUpdateErr(err error) error {
	if errors.Is(err, repo.ErrConflict) {
		return apierr.Conflict("email already in use")
	}
	return err
}

// generateToken returns a random URL-safe token and its storage hash.
func generateToken() (token, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b[:])
	return token, hashToken(token), nil
}

// hashToken returns the hex SHA-256 of a raw token (what we store/look up by).
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
