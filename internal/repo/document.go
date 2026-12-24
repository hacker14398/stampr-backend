package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// DocumentRepo is the storage contract for application documents. All
// account-scoped reads/writes verify ownership through the two-hop chain
// application → booking → account (applications carry no account_id).
type DocumentRepo interface {
	// Create inserts a document row. Populates generated fields on d. Returns
	// ErrConflict if the s3_key is already used.
	Create(ctx context.Context, d *domain.ApplicationDocument) error
	// ListByApplication returns the account's active documents for an application.
	ListByApplication(ctx context.Context, accountID, applicationID uuid.UUID) ([]*domain.ApplicationDocument, error)
	// GetByID returns one active document owned by the account, or ErrNotFound.
	GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationDocument, error)
	// UpdateScanResult records the scan verdict + completion time for a document.
	UpdateScanResult(ctx context.Context, id uuid.UUID, status domain.DocumentScanStatus, completedAt time.Time) error
	// SoftDelete marks the account's document inactive. Returns ErrNotFound if
	// it does not exist or is already inactive.
	SoftDelete(ctx context.Context, accountID, id uuid.UUID) error
}
