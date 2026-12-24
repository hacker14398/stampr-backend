package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// PasswordResetTokenRepo is the storage contract for forgot-password tokens.
type PasswordResetTokenRepo interface {
	// Create inserts a token. On success it populates t.ID and t.CreatedAt.
	Create(ctx context.Context, t *domain.PasswordResetToken) error
	// GetActiveByHash returns the unconsumed, unexpired token for tokenHash, or
	// ErrNotFound.
	GetActiveByHash(ctx context.Context, tokenHash string) (*domain.PasswordResetToken, error)
	// Consume marks a token as used.
	Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error
	// InvalidateForAccount consumes all active tokens for an account so only the
	// newest request is valid.
	InvalidateForAccount(ctx context.Context, accountID uuid.UUID, consumedAt time.Time) error
}
