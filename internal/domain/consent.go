package domain

import (
	"time"

	"github.com/google/uuid"
)

// ConsentType identifies the purpose of a granular consent grant.
type ConsentType string

const (
	ConsentTypeProcessing          ConsentType = "processing"
	ConsentTypeEmbassySharing      ConsentType = "embassy_sharing"
	ConsentTypeMarketingEmail      ConsentType = "marketing_email"
	ConsentTypeMarketingSMS        ConsentType = "marketing_sms"
	ConsentTypeCookiesNonEssential ConsentType = "cookies_non_essential"
)

// Consent records one grant of a specific consent type with the exact text
// shown to the user at grant time (DPDP version snapshot).
type Consent struct {
	ID              uuid.UUID
	AccountID       uuid.UUID
	ConsentType     ConsentType
	ConsentVersion  string
	GrantedAt       time.Time
	RevokedAt       *time.Time
	TextSnapshot    string
	IPAddress       *string
	UserAgent       *string
}

// IsActive reports whether the consent has not been revoked.
func (c *Consent) IsActive() bool {
	return c.RevokedAt == nil
}
