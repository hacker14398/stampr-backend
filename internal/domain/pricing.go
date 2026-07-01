package domain

import (
	"time"

	"github.com/google/uuid"
)

// ProcessingSpeed is the service tier that affects price and SLA (DB enum
// `processing_speed`).
type ProcessingSpeed string

const (
	ProcessingSpeedNormal       ProcessingSpeed = "normal"
	ProcessingSpeedExpress      ProcessingSpeed = "express"
	ProcessingSpeedSuperExpress ProcessingSpeed = "super_express"
)

// EntryType is single- vs multiple-entry (DB enum `entry_type`).
type EntryType string

const (
	EntryTypeSingle   EntryType = "single"
	EntryTypeMultiple EntryType = "multiple"
)

// AgeBand distinguishes adult vs minor pricing (DB enum `age_band`).
type AgeBand string

const (
	AgeBandAdult AgeBand = "adult"
	AgeBandMinor AgeBand = "minor"
)

// PricingEntry is one row of the pricing matrix (spec §2.10). A nil
// ValidityLabel or EntryType means the row applies to all values of that
// dimension; AgeBand is always concrete. Fees are in paise.
type PricingEntry struct {
	ID              uuid.UUID
	VisaTypeID      uuid.UUID
	ProcessingSpeed ProcessingSpeed
	ValidityLabel   *string
	EntryType       *EntryType
	AgeBand         AgeBand
	ServiceFeePaise int64
	EmbassyFeePaise int64

	MinApplicantsForGroupDiscount *int
	GroupDiscountPercent          *int
	IsActive                      bool

	CreatedAt time.Time
	UpdatedAt time.Time
}
