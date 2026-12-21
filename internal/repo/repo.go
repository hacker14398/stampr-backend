// Package repo defines storage contracts for the domain aggregates.
// Implementations live in repo/postgres and can be swapped without touching
// callers (the seam that lets us move from hand-written pgx to sqlc later).
package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/domain"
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
	// Update persists mutable fields and refreshes a.UpdatedAt. Returns
	// ErrNotFound if the account does not exist, ErrConflict on a unique clash.
	Update(ctx context.Context, a *domain.Account) error
}
