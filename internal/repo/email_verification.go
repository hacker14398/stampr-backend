package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// EmailVerificationTokenRepo is the storage contract for email-change tokens.
type EmailVerificationTokenRepo interface {
	// Create inserts a token. On success it populates t.ID and t.CreatedAt.
	Create(ctx context.Context, t *domain.EmailVerificationToken) error
	// GetActiveByHash returns the unconsumed, unexpired token for tokenHash, or
	// ErrNotFound.
	GetActiveByHash(ctx context.Context, tokenHash string) (*domain.EmailVerificationToken, error)
	// GetActiveForAccount returns the account's newest unconsumed, unexpired
	// token (the pending email change), or ErrNotFound when none is pending.
	GetActiveForAccount(ctx context.Context, accountID uuid.UUID) (*domain.EmailVerificationToken, error)
	// Consume marks a token as used.
	Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error
	// InvalidateForAccount consumes all active tokens for an account so only the
	// newest change request is valid.
	InvalidateForAccount(ctx context.Context, accountID uuid.UUID, consumedAt time.Time) error
}
