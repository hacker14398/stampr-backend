// Package domain holds the core entities and their value types. Domain types
// are persistence-agnostic; repositories (internal/repo) translate them to and
// from storage.
package domain

import (
	"time"

	"github.com/google/uuid"
)

// AccountType distinguishes individual vs business accounts.
type AccountType string

const (
	AccountTypeIndividual AccountType = "individual"
	AccountTypeBusiness   AccountType = "business"
)

// AccountStatus is the lifecycle state of an account.
type AccountStatus string

const (
	AccountStatusActive         AccountStatus = "active"
	AccountStatusSuspended      AccountStatus = "suspended"
	AccountStatusPendingErasure AccountStatus = "pending_erasure"
	AccountStatusErased         AccountStatus = "erased"
)

// Account is the login-holder entity (individual or business).
//
// Business-only fields are nil for individual accounts. The reverse invariant
// (business accounts must carry a legal name) is enforced by a DB CHECK
// constraint as well as application-level validation.
type Account struct {
	ID              uuid.UUID
	AccountType     AccountType
	Email           string
	Phone           string
	PasswordHash    string
	EmailVerifiedAt *time.Time
	PhoneVerifiedAt *time.Time
	Status          AccountStatus

	BusinessLegalName *string
	BusinessGSTIN     *string
	BusinessPAN       *string
	BusinessAddress   map[string]any

	LastLoginAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
