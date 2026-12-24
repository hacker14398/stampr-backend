// Package repo defines storage contracts for the domain aggregates.
// Implementations live in repo/postgres and can be swapped without touching
// callers (the seam that lets us move from hand-written pgx to sqlc later).
package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// ErrNotFound is returned when a requested resource does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned on a unique-constraint violation (e.g. duplicate
// email or phone).
var ErrConflict = errors.New("conflict")

// ErrInvalidCursor is returned when a pagination cursor cannot be decoded.
var ErrInvalidCursor = errors.New("invalid cursor")

// The errors below refine ErrConflict for guarded writes; each wraps it, so
// errors.Is(err, ErrConflict) still holds for callers that do not care which.
var (
	// ErrInvalidState is returned when a guarded state change finds the row,
	// under its lock, in a state the state machine does not allow it from.
	ErrInvalidState = fmt.Errorf("%w: invalid state for this change", ErrConflict)
	// ErrStale is returned when a row changed between the caller's read and the
	// guarded write (e.g. a booking re-priced while its order was created).
	ErrStale = fmt.Errorf("%w: changed since it was read", ErrConflict)
	// ErrActiveApplication is returned when an applicant already has an active
	// (or, for checkout, an in-checkout) application for the same destination
	// and visa type.
	ErrActiveApplication = fmt.Errorf("%w: applicant has an active application", ErrConflict)
)

// AccountRepo is the storage contract for accounts.
type AccountRepo interface {
	// Create inserts a new account. On success it populates a.ID, a.CreatedAt,
	// and a.UpdatedAt. Returns ErrConflict if the email or phone is taken.
	Create(ctx context.Context, a *domain.Account) error
	GetByID(ctx context.Context, id uuid.UUID) (*domain.Account, error)
	GetByEmail(ctx context.Context, email string) (*domain.Account, error)
	GetByPhone(ctx context.Context, phone string) (*domain.Account, error)

	// Targeted writes. Each updates only the named columns, so a write based on
	// an earlier read can never put back a stale password hash, email or status
	// (H3: a login that read the row before a password reset must not undo it).
	// There is deliberately no whole-row Update. All return ErrNotFound if the
	// account does not exist.

	// TouchLastLogin stamps last_login_at.
	TouchLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error
	// UpdatePassword replaces password_hash.
	UpdatePassword(ctx context.Context, id uuid.UUID, passwordHash string) error
	// MarkPhoneVerified sets phone_verified_at if it is not already set and
	// returns the account as stored afterwards.
	MarkPhoneVerified(ctx context.Context, id uuid.UUID, at time.Time) (*domain.Account, error)
	// UpdateEmail switches the email and marks it verified. Returns ErrConflict
	// if another account holds the address.
	UpdateEmail(ctx context.Context, id uuid.UUID, email string, verifiedAt time.Time) error
	// UpdateBusinessAddress replaces business_address (nil or empty clears it).
	UpdateBusinessAddress(ctx context.Context, id uuid.UUID, addr map[string]any) error
	// UpdateFullName replaces full_name (nil clears it). The caller has
	// already normalised the name (domain.NormalizeFullName).
	UpdateFullName(ctx context.Context, id uuid.UUID, fullName *string) error
}

// SignupRepo writes a signup atomically (H5).
type SignupRepo interface {
	// CreateAccountWithConsents inserts the account and its consent rows in one
	// transaction, populating a.ID/CreatedAt/UpdatedAt and each consent's
	// ID/AccountID/GrantedAt. The accounts listed in supersede are deleted first
	// (with their OTPs and consents, by cascade), but only while they are still
	// active and phone-unverified; if any of them was verified or changed in the
	// meantime nothing is written and ErrConflict is returned. ErrConflict is
	// also returned when the email or phone is taken by another account.
	CreateAccountWithConsents(ctx context.Context, a *domain.Account, consents []domain.Consent, supersede []uuid.UUID) error
}
