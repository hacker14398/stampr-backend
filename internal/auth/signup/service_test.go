package signup_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/consent"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
)

// Phase 1 contract §1: full_name is required for individual accounts and
// checked (trimmed, 1-100 characters) before anything is written. The service
// is built without repos: reaching them would panic.
func TestSignupFullNameRules(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name     string
		acctType domain.AccountType
		fullName *string
	}{
		{"individual without full_name", domain.AccountTypeIndividual, nil},
		{"individual with blank full_name", domain.AccountTypeIndividual, str("   ")},
		{"individual with 101 characters", domain.AccountTypeIndividual, str(strings.Repeat("a", 101))},
		{"individual with a line break", domain.AccountTypeIndividual, str("Asha\nVerma")},
		{"business with 101 characters", domain.AccountTypeBusiness, str(strings.Repeat("a", 101))},
	}
	svc := signup.NewService(nil, nil, nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := signup.Input{
				AccountType:   tc.acctType,
				Email:         "a@example.com",
				Phone:         "+919876543210",
				PlainPassword: "secret123",
				FullName:      tc.fullName,
				Consents: []signup.ConsentInput{
					{Type: domain.ConsentTypeProcessing, Version: consent.VersionV1, Granted: true},
					{Type: domain.ConsentTypeEmbassySharing, Version: consent.VersionV1, Granted: true},
				},
			}
			if tc.acctType == domain.AccountTypeBusiness {
				in.BusinessLegalName, in.BusinessGSTIN, in.BusinessPAN = str("Acme"), str("29ABCDE1234F1Z5"), str("ABCDE1234F")
			}
			_, err := svc.Signup(context.Background(), in)
			var api *apierr.Error
			if !apierr.Is(err, apierr.CodeValidationFailed) {
				t.Fatalf("got %v, want validation_failed", err)
			}
			api = apierr.Map(err)
			if len(api.Details) != 1 || api.Details[0].Field != "full_name" {
				t.Fatalf("details %+v", api.Details)
			}
		})
	}
}
