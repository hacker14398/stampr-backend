package domain

import (
	"time"

	"github.com/google/uuid"
)

// EmailVerificationToken is a single-use credential for the email-change flow
// (PATCH /me). The new address is held here (NewEmail) and only written onto the
// account once the token is confirmed; the account's current email keeps working
// until then. The raw token is delivered by email; only TokenHash is stored.
type EmailVerificationToken struct {
	ID         uuid.UUID
	AccountID  uuid.UUID
	NewEmail   string
	TokenHash  string
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}
