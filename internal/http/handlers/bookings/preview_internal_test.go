package bookings

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

func TestPreviewTemplateEscapesAndHandlesNils(t *testing.T) {
	last4 := "4321"
	p := &domain.ApplicationPreview{
		ApplicationID:       uuid.New(),
		UserFacingStatus:    "draft",
		DestinationName:     "France",
		VisaTypeName:        "Schengen Tourist",
		ProcessingSpeed:     "express",
		ServiceFeePaise:     200000,
		EmbassyFeePaise:     850050,
		FirstName:           `<script>alert(1)</script>`,
		LastName:            "Singh",
		DateOfBirth:         time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC),
		Gender:              "male",
		Nationality:         "IND",
		PassportNumberLast4: &last4,
	}
	var b strings.Builder
	if err := previewTmpl.Execute(&b, p); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := b.String()
	for _, want := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"•••• 4321",
		"10 May 1990",
		"₹2000.00", "₹8500.50", "₹10500.50",
		"Not provided", // nil expiry/email/phone
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script>", "<nil>", "0x"} {
		if strings.Contains(html, bad) {
			t.Errorf("unexpected %q in output", bad)
		}
	}
}
