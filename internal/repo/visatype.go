package repo

import (
	"context"

	"github.com/itachi47/stampr-backend/internal/domain"
)

// VisaTypeRepo reads the (global, unscoped) visa-type catalogue. Only active
// visa types are ever returned.
type VisaTypeRepo interface {
	// ListByCountry returns the country's active visa types, ordered by code.
	ListByCountry(ctx context.Context, countryCode string) ([]*domain.VisaType, error)
	// GetByCountryAndCode returns one active visa type, or ErrNotFound.
	GetByCountryAndCode(ctx context.Context, countryCode, code string) (*domain.VisaType, error)
}
