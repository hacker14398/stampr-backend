// Package consent holds consent text versions shown at grant time (spec §9.1).
package consent

import (
	"fmt"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// VersionV1 is the launch consent text bundle.
const VersionV1 = "v1.0"

// Text returns the exact consent language for type+version, or false if unknown.
func Text(t domain.ConsentType, version string) (string, bool) {
	byVersion, ok := catalog[t]
	if !ok {
		return "", false
	}
	text, ok := byVersion[version]
	return text, ok
}

// catalog is the in-repo consent snapshot source until admin CMS lands.
var catalog = map[domain.ConsentType]map[string]string{
	domain.ConsentTypeProcessing: {
		VersionV1: "I consent to VisaPortal processing my personal data to provide visa application services.",
	},
	domain.ConsentTypeEmbassySharing: {
		VersionV1: "I consent to VisaPortal sharing my application data with embassies, consulates, and their appointed service providers as required to process my visa.",
	},
	domain.ConsentTypeMarketingEmail: {
		VersionV1: "I consent to receive marketing emails from VisaPortal about products, offers, and travel updates.",
	},
	domain.ConsentTypeMarketingSMS: {
		VersionV1: "I consent to receive marketing SMS from VisaPortal about products, offers, and travel updates.",
	},
	// Phase 1: the web cookie banner records this choice at signup.
	// Placeholder wording until counsel signs off the cookie policy (§15).
	domain.ConsentTypeCookiesNonEssential: {
		VersionV1: "I consent to VisaPortal using non-essential cookies (analytics and preferences) on this device.",
	},
}

// RequiredAtSignup are consents that must be granted to create an account.
var RequiredAtSignup = []domain.ConsentType{
	domain.ConsentTypeProcessing,
	domain.ConsentTypeEmbassySharing,
}

// ValidateGrant checks type/version and that required consents are granted.
func ValidateGrant(grants map[domain.ConsentType]bool, versions map[domain.ConsentType]string) error {
	for _, required := range RequiredAtSignup {
		if !grants[required] {
			return fmt.Errorf("consent %s must be granted", required)
		}
		ver := versions[required]
		if _, ok := Text(required, ver); !ok {
			return fmt.Errorf("unknown consent version for %s", required)
		}
	}
	for t, granted := range grants {
		if !granted {
			continue
		}
		ver := versions[t]
		if _, ok := Text(t, ver); !ok {
			return fmt.Errorf("unknown consent version for %s", t)
		}
	}
	return nil
}
