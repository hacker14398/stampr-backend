package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// ConsentRepo is the storage contract for account consents.
type ConsentRepo interface {
	// Create inserts a new consent grant. On success it populates c.ID and
	// c.GrantedAt.
	Create(ctx context.Context, c *domain.Consent) error
	// ListByAccount returns all consent rows for an account (active and
	// revoked), newest first.
	ListByAccount(ctx context.Context, accountID uuid.UUID) ([]domain.Consent, error)
	// Revoke sets revoked_at on an active consent. Returns ErrNotFound when the
	// row does not exist or is already revoked.
	Revoke(ctx context.Context, id uuid.UUID, revokedAt time.Time) error
}
