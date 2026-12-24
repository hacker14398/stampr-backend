package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// PricingRepo reads the (global, unscoped) pricing matrix. Only active rows are
// ever returned.
type PricingRepo interface {
	// ListByVisaType returns the visa type's active pricing rows. Used for both
	// the visa-type detail view and quote resolution.
	ListByVisaType(ctx context.Context, visaTypeID uuid.UUID) ([]*domain.PricingEntry, error)
}
