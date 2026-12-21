// Package domain holds the core entities and their value types. Domain types
// are persistence-agnostic; repositories (internal/repo) translate them to and
// from storage.
package domain

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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

	// FullName is the account holder's name (Phase 1). Required at signup for
	// individual accounts, optional for business; nil for accounts created
	// before it existed.
	FullName *string

	BusinessLegalName *string
	BusinessGSTIN     *string
	BusinessPAN       *string
	BusinessAddress   map[string]any

	LastLoginAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// FullNameMaxLen is the longest accepted full name, in characters.
const FullNameMaxLen = 100

// Full-name validation errors (see NormalizeFullName).
var (
	ErrFullNameEmpty   = errors.New("must not be empty")
	ErrFullNameTooLong = errors.New("must be at most 100 characters")
	ErrFullNameInvalid = errors.New("must not contain control characters")
)

// NormalizeFullName trims surrounding whitespace and checks the result is 1 to
// FullNameMaxLen characters with no control characters (a name is printed in
// emails and on documents, so line breaks and the like are refused).
func NormalizeFullName(s string) (string, error) {
	n := strings.TrimSpace(s)
	if n == "" {
		return "", ErrFullNameEmpty
	}
	if utf8.RuneCountInString(n) > FullNameMaxLen {
		return "", ErrFullNameTooLong
	}
	for _, r := range n {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return "", ErrFullNameInvalid
		}
	}
	return n, nil
}

// DisplayName is the short name the apps greet the account holder with: the
// first word of the full name, else the business legal name, else the part of
// the email before "@". It is never empty for a stored account.
func (a *Account) DisplayName() string {
	if a.FullName != nil {
		if words := strings.Fields(*a.FullName); len(words) > 0 {
			return words[0]
		}
	}
	if a.BusinessLegalName != nil {
		if name := strings.TrimSpace(*a.BusinessLegalName); name != "" {
			return name
		}
	}
	local, _, _ := strings.Cut(a.Email, "@")
	return local
}
