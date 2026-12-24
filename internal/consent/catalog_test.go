package consent_test

import (
	"testing"

	"github.com/hacker14398/stampr-backend/internal/consent"
	"github.com/hacker14398/stampr-backend/internal/domain"
)

func TestValidateGrantRequired(t *testing.T) {
	grants := map[domain.ConsentType]bool{
		domain.ConsentTypeProcessing:     true,
		domain.ConsentTypeEmbassySharing: true,
	}
	versions := map[domain.ConsentType]string{
		domain.ConsentTypeProcessing:     consent.VersionV1,
		domain.ConsentTypeEmbassySharing: consent.VersionV1,
	}
	if err := consent.ValidateGrant(grants, versions); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestValidateGrantMissingRequired(t *testing.T) {
	grants := map[domain.ConsentType]bool{
		domain.ConsentTypeProcessing: true,
	}
	versions := map[domain.ConsentType]string{
		domain.ConsentTypeProcessing: consent.VersionV1,
	}
	if err := consent.ValidateGrant(grants, versions); err == nil {
		t.Fatal("expected error for missing embassy_sharing")
	}
}

// Phase 1: cookies_non_essential is an optional consent with v1.0 text.
func TestCookiesNonEssentialConsent(t *testing.T) {
	if _, ok := consent.Text(domain.ConsentTypeCookiesNonEssential, consent.VersionV1); !ok {
		t.Fatal("no v1.0 text for cookies_non_essential")
	}
	grants := map[domain.ConsentType]bool{
		domain.ConsentTypeProcessing:          true,
		domain.ConsentTypeEmbassySharing:      true,
		domain.ConsentTypeCookiesNonEssential: true,
	}
	versions := map[domain.ConsentType]string{
		domain.ConsentTypeProcessing:          consent.VersionV1,
		domain.ConsentTypeEmbassySharing:      consent.VersionV1,
		domain.ConsentTypeCookiesNonEssential: consent.VersionV1,
	}
	if err := consent.ValidateGrant(grants, versions); err != nil {
		t.Fatalf("granted cookies_non_essential refused: %v", err)
	}
	versions[domain.ConsentTypeCookiesNonEssential] = "v9"
	if err := consent.ValidateGrant(grants, versions); err == nil {
		t.Fatal("unknown cookies_non_essential version accepted")
	}
}
