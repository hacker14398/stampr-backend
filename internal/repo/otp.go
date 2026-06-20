package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/domain"
)

// OTPRepo is the storage contract for OTP challenges.
type OTPRepo interface {
	// Create inserts a new OTP row. On success it populates o.ID and o.CreatedAt.
	Create(ctx context.Context, o *domain.OTPCode) error
	// GetActive returns the newest unconsumed, unexpired OTP for phone+purpose.
	GetActive(ctx context.Context, phone string, purpose domain.OTPPurpose) (*domain.OTPCode, error)
	// Consume marks an OTP as used.
	Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error
	// IncrementAttempts bumps the attempt counter. Returns ErrNotFound if missing.
	IncrementAttempts(ctx context.Context, id uuid.UUID) error
	// InvalidateActive marks all active OTPs for phone+purpose as consumed so a
	// fresh code can be issued.
	InvalidateActive(ctx context.Context, phone string, purpose domain.OTPPurpose, consumedAt time.Time) error
}
