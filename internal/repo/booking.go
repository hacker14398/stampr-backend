package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/domain"
)

// BookingRepo is the storage contract for bookings and their applications. All
// reads and writes are account-scoped. Creating a booking and its applications
// is atomic.
type BookingRepo interface {
	// Create inserts a booking and one application per element of apps in a
	// single transaction. On success it populates generated fields (IDs,
	// timestamps) on b and each app. Returns ErrConflict if any applicant
	// already has an active application for the destination + visa type.
	Create(ctx context.Context, b *domain.Booking, apps []*domain.Application) error
	// GetByID returns the account's booking, or ErrNotFound.
	GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.Booking, error)
	// ListByAccount returns the account's bookings, newest first.
	ListByAccount(ctx context.Context, accountID uuid.UUID) ([]*domain.Booking, error)
	// Update persists mutable booking fields (status, cancellation, snapshot)
	// scoped to the account. Returns ErrNotFound if it does not exist.
	Update(ctx context.Context, b *domain.Booking) error
	// ReplaceDraft updates the booking and replaces its application set in one
	// transaction. Callers must have verified the booking is a draft owned by
	// the account. Returns ErrConflict on a passport/active-application clash.
	ReplaceDraft(ctx context.Context, b *domain.Booking, apps []*domain.Application) error
	// ListApplications returns the applications of the account's booking.
	ListApplications(ctx context.Context, accountID, bookingID uuid.UUID) ([]*domain.Application, error)
	// GetApplication returns one application belonging to the account (via its
	// booking), or ErrNotFound.
	GetApplication(ctx context.Context, accountID, id uuid.UUID) (*domain.Application, error)
	// ListStateHistory returns the application's state changes, oldest first.
	// Empty (not ErrNotFound) when the application is not the account's.
	ListStateHistory(ctx context.Context, accountID, id uuid.UUID) ([]domain.ApplicationStateChange, error)
	// GetApplicationPreview returns the preview read model for one of the
	// account's applications, or ErrNotFound. It ignores catalogue is_active
	// and applicant soft-delete so past applications stay viewable.
	GetApplicationPreview(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationPreview, error)
}
