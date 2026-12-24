package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// ApplicantRepo is the storage contract for applicants. All reads and writes are
// scoped by account_id so a caller can only ever touch their own applicants, and
// soft-deleted rows are excluded.
type ApplicantRepo interface {
	// Create inserts an applicant. On success it populates a.ID, a.CreatedAt,
	// a.UpdatedAt. Returns ErrConflict if the passport number is already
	// registered to the account.
	Create(ctx context.Context, a *domain.Applicant) error
	// GetByID returns the account's applicant, or ErrNotFound.
	GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.Applicant, error)
	// ListByAccount returns the account's applicants, newest first.
	ListByAccount(ctx context.Context, accountID uuid.UUID) ([]*domain.Applicant, error)
	// Update persists mutable fields and refreshes a.UpdatedAt. The passport
	// number is only re-encrypted when a.PassportNumber is non-nil. Returns
	// ErrNotFound if the applicant does not exist for the account, ErrConflict on
	// a passport clash.
	Update(ctx context.Context, a *domain.Applicant) error
	// SoftDelete marks the account's applicant deleted. Returns ErrNotFound if it
	// does not exist (or is already deleted).
	SoftDelete(ctx context.Context, accountID, id uuid.UUID, deletedAt time.Time) error
}
