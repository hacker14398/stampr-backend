// Package passwordreset implements the forgot-password flow (spec §5.2): a
// caller requests a reset by email, receives a single-use token, and confirms
// with that token plus a new password. It is unauthenticated end to end, so it
// must never leak whether an email is registered.
package passwordreset

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/async"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/email"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

// TokenTTL is how long a reset token stays valid (spec §5.2).
const TokenTTL = 30 * time.Minute

// sessionRevoker revokes every login for an account after a reset: web
// sessions and mobile token logins (session.Revokers in production).
type sessionRevoker interface {
	DeleteAllForAccount(ctx context.Context, accountID uuid.UUID) error
}

// Service runs the forgot-password request and confirm steps.
type Service struct {
	accounts repo.AccountRepo
	tokens   repo.PasswordResetTokenRepo
	mailer   email.Provider
	sessions sessionRevoker
	from     email.Address
	links    weblink.Builder
	dispatch async.Dispatcher
}

// NewService returns a forgot-password service. links builds the reset link
// ({WEB_BASE_URL}/reset/confirm?token=…) that goes in the email.
func NewService(accounts repo.AccountRepo, tokens repo.PasswordResetTokenRepo, mailer email.Provider, sessions sessionRevoker, from email.Address, links weblink.Builder) *Service {
	return &Service{accounts: accounts, tokens: tokens, mailer: mailer, sessions: sessions, from: from, links: links, dispatch: async.Inline{}}
}

// WithDispatcher sets where Request does its lookup and mailing (a background
// runner in production). It returns s for chaining.
func (s *Service) WithDispatcher(d async.Dispatcher) *Service {
	if d != nil {
		s.dispatch = d
	}
	return s
}

// Request starts a reset for emailAddr. It always succeeds from the caller's
// point of view: the lookup, token and mail happen on the dispatcher after the
// response, so neither the status, the body nor the response time reveals
// whether the email is registered (M4). Failures are logged.
func (s *Service) Request(ctx context.Context, emailAddr string) error {
	s.dispatch.Go(ctx, "password_reset.request", func(ctx context.Context) error {
		return s.issue(ctx, emailAddr)
	})
	return nil
}

// issue creates a token for the account with this email and mails it. Unknown
// emails are a silent no-op.
func (s *Service) issue(ctx context.Context, emailAddr string) error {
	account, err := s.accounts.GetByEmail(ctx, emailAddr)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		return err
	}

	token, hash, err := generateToken()
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	// Only the newest request should be usable.
	if err := s.tokens.InvalidateForAccount(ctx, account.ID, now); err != nil {
		return err
	}
	row := &domain.PasswordResetToken{
		AccountID: account.ID,
		TokenHash: hash,
		ExpiresAt: now.Add(TokenTTL),
	}
	if err := s.tokens.Create(ctx, row); err != nil {
		return err
	}

	msg := email.Message{
		Subject: "Reset your password",
		Text: fmt.Sprintf(
			"Hi %s,\n\nWe received a request to reset your password. Open this link to choose a new one:\n\n"+
				"%s\n\nThe link works once and expires in %d minutes. "+
				"If you did not ask for this, you can ignore this email; your password stays the same.\n",
			account.DisplayName(), s.links.PasswordReset(token), int(TokenTTL.Minutes()),
		),
	}
	return s.mailer.Send(ctx, s.from, email.Address(account.Email), msg)
}

// Confirm validates the token, sets the new password, and revokes all sessions
// for the account.
//
// The token is consumed first (single-use, atomically), so two concurrent
// confirms with the same token cannot both set a password. The password is
// then written with a targeted update: no other column is touched (H3).
func (s *Service) Confirm(ctx context.Context, token, newPassword string) error {
	if err := password.Validate(newPassword); err != nil {
		return apierr.ValidationFailed(err.Error(), []apierr.FieldDetail{{Field: "new_password", Issue: err.Error()}})
	}

	row, err := s.tokens.GetActiveByHash(ctx, hashToken(token))
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return apierr.ValidationFailed("invalid or expired token", nil)
		}
		return err
	}

	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}

	if err := s.tokens.Consume(ctx, row.ID, time.Now().UTC()); err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return apierr.ValidationFailed("invalid or expired token", nil)
		}
		return err
	}
	if err := s.accounts.UpdatePassword(ctx, row.AccountID, hash); err != nil {
		return err
	}

	// Revoke every login, web sessions and mobile token logins alike: a
	// password reset means the old credentials (and anything signed in with
	// them) are no longer trusted.
	return s.sessions.DeleteAllForAccount(ctx, row.AccountID)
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
