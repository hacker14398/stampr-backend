package domain

import (
	"time"

	"github.com/google/uuid"
)

// PasswordResetToken is a single-use credential for the forgot-password flow.
// The raw token is delivered to the user (by email); only TokenHash is stored.
type PasswordResetToken struct {
	ID         uuid.UUID
	AccountID  uuid.UUID
	TokenHash  string
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}
