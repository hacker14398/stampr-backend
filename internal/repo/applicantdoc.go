package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// ApplicantDocRepo is the storage contract for applicant identity documents.
// All account-scoped reads/writes verify ownership one-hop through
// applicant_documents → applicants.account_id.
type ApplicantDocRepo interface {
	// Create inserts a document row. Populates generated fields on d. Returns
	// ErrConflict on the s3_key or one-active-passport unique violation.
	Create(ctx context.Context, d *domain.ApplicantDocument) error
	// ListByApplicant returns the account's active documents for an applicant.
	ListByApplicant(ctx context.Context, accountID, applicantID uuid.UUID) ([]*domain.ApplicantDocument, error)
	// GetByID returns one active document owned by the account, or ErrNotFound.
	GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicantDocument, error)
	// UpdateScanResult records the scan verdict + completion time for a document.
	UpdateScanResult(ctx context.Context, id uuid.UUID, status domain.DocumentScanStatus, completedAt time.Time) error
	// SoftDelete marks the account's document inactive. Returns ErrNotFound if it
	// does not exist or is already inactive.
	SoftDelete(ctx context.Context, accountID, id uuid.UUID) error
	// ActivePassportExists reports whether the account's applicant already has an
	// active passport document (the pre-check for the one-passport rule).
	ActivePassportExists(ctx context.Context, accountID, applicantID uuid.UUID) (bool, error)
}
