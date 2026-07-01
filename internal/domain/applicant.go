package domain

import (
	"time"

	"github.com/google/uuid"
)

// Gender enumerates applicant gender values (DB enum `gender`).
type Gender string

const (
	GenderMale   Gender = "male"
	GenderFemale Gender = "female"
	GenderOther  Gender = "other"
)

// Applicant is a person an account files visa applications for (spec §2.3).
//
// PassportNumber carries the plaintext only at the boundaries: it is set by the
// caller on create/update (the repo encrypts it) and is left nil on normal
// reads, which expose PassportNumberLast4 for display instead. The full number
// is decrypted only when a downstream flow explicitly needs it.
type Applicant struct {
	ID          uuid.UUID
	AccountID   uuid.UUID
	FirstName   string
	MiddleName  *string
	LastName    string
	DateOfBirth time.Time
	Gender      Gender
	Nationality string

	PassportNumber         *string // plaintext in/out; encrypted at rest
	PassportNumberLast4    *string // populated on read for display
	PassportExpiryDate     *time.Time
	PassportIssuingCountry *string

	Phone   *string
	Email   *string
	Address map[string]any

	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}
