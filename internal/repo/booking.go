package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// BookingRepo is the storage contract for bookings and their applications. All
// reads and writes are account-scoped. Writes that change a booking lock its
// row first and validate status changes against internal/state, writing
// application_state_history in the same transaction.
type BookingRepo interface {
	// Create inserts a booking and one application per element of apps in a
	// single transaction. On success it populates generated fields (IDs,
	// timestamps) on b and each app. Returns ErrActiveApplication if any
	// applicant already has a post-payment active application for the
	// destination + visa type.
	Create(ctx context.Context, b *domain.Booking, apps []*domain.Application) error
	// GetByID returns the account's booking, or ErrNotFound.
	GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.Booking, error)
	// ListByAccount returns the account's bookings, newest first.
	ListByAccount(ctx context.Context, accountID uuid.UUID) ([]*domain.Booking, error)
	// UpdateDraft applies a re-priced draft: the booking's options and total,
	// and the desired application set (one per applicant, with fees). In one
	// transaction it locks the booking and requires it to be a draft owned by
	// b.AccountID (ErrNotFound / ErrInvalidState) and unmodified since
	// expectedUpdatedAt (ErrStale). Applications are diffed by applicant:
	// kept ones are updated in place (same id, documents and history), new
	// ones inserted, dropped ones deleted (draft only). Populates IDs,
	// statuses and timestamps on b and apps. Returns ErrActiveApplication if an
	// added applicant already has a post-payment active application.
	UpdateDraft(ctx context.Context, b *domain.Booking, apps []*domain.Application, expectedUpdatedAt time.Time) error
	// Cancel cancels the account's booking in one transaction: the booking (if
	// the booking machine allows the account to cancel it from its current
	// state, else ErrInvalidState), all its applications (each validated by the
	// application machine), and any open payment order (voided as failed).
	// Returns the updated booking, or ErrNotFound.
	Cancel(ctx context.Context, accountID, id uuid.UUID, reason string) (*domain.Booking, error)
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
