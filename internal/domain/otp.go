package domain

import (
	"time"

	"github.com/google/uuid"
)

// OTPPurpose identifies why an OTP was issued.
type OTPPurpose string

const (
	OTPPurposeSignup         OTPPurpose = "signup"
	OTPPurposePasswordChange OTPPurpose = "password_change"
)

// OTPCode is a stored OTP challenge (code is bcrypt-hashed at rest).
type OTPCode struct {
	ID          uuid.UUID
	AccountID   *uuid.UUID
	Phone       string
	Purpose     OTPPurpose
	CodeHash    string
	Attempts    int
	MaxAttempts int
	ExpiresAt   time.Time
	ConsumedAt  *time.Time
	CreatedAt   time.Time
}

// IsActive reports whether the OTP can still be verified.
func (o *OTPCode) IsActive() bool {
	return o.ConsumedAt == nil && o.Attempts < o.MaxAttempts && time.Now().Before(o.ExpiresAt)
}
