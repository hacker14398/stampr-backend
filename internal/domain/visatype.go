package domain

import (
	"time"

	"github.com/google/uuid"
)

// VisaType is a specific visa category for a destination, e.g. tourist or
// business (spec §2.10). code is unique within a country_code.
type VisaType struct {
	ID                    uuid.UUID
	CountryCode           string
	Code                  string
	DisplayName           string
	Description           *string
	RequirementsMarkdown  *string
	DefaultProcessingDays int
	IsActive              bool

	CreatedAt time.Time
	UpdatedAt time.Time
}
