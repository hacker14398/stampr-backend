package consent_test

import (
	"testing"

	"github.com/itachi47/stampr-backend/internal/consent"
	"github.com/itachi47/stampr-backend/internal/domain"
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
