// Package repo defines storage contracts for the domain aggregates.
// Implementations live in repo/postgres and can be swapped without touching
// callers (the seam that lets us move from hand-written pgx to sqlc later).
package repo

import (
	"context"
	"errors"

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
