package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// OTPRepo is the storage contract for OTP challenges.
type OTPRepo interface {
	// Create inserts a new OTP row. On success it populates o.ID and o.CreatedAt.
	Create(ctx context.Context, o *domain.OTPCode) error
	// GetActive returns the newest unconsumed, unexpired OTP for phone+purpose.
	GetActive(ctx context.Context, phone string, purpose domain.OTPPurpose) (*domain.OTPCode, error)
	// ClaimAttempt atomically increments the attempt counter of the newest
	// active OTP for phone+purpose and returns it with the incremented count.
	// The increment happens before the caller compares the code, and only while
	// attempts < max_attempts, so parallel guesses can never exceed the cap (M2).
	// Returns ErrNotFound when no active OTP has attempts left.
	ClaimAttempt(ctx context.Context, phone string, purpose domain.OTPPurpose) (*domain.OTPCode, error)
	// Consume marks an OTP as used.
	Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error
	// InvalidateActive marks all active OTPs for phone+purpose as consumed so a
	// fresh code can be issued.
	InvalidateActive(ctx context.Context, phone string, purpose domain.OTPPurpose, consumedAt time.Time) error
}
