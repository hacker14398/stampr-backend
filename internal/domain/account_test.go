package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

func strPtr(s string) *string { return &s }

func TestDisplayName(t *testing.T) {
	cases := []struct {
		name string
		acct domain.Account
		want string
	}{
		{"first word of full name", domain.Account{FullName: strPtr("Asha  Rani Verma"), Email: "a@x.in"}, "Asha"},
		{"single-word full name", domain.Account{FullName: strPtr("Madonna"), Email: "m@x.in"}, "Madonna"},
		{"full name wins over business name", domain.Account{FullName: strPtr("Ravi Kumar"), BusinessLegalName: strPtr("Acme Travels"), Email: "r@x.in"}, "Ravi"},
		{"business legal name", domain.Account{BusinessLegalName: strPtr("Acme Travels Pvt Ltd"), Email: "ops@acme.in"}, "Acme Travels Pvt Ltd"},
		{"blank full name falls through", domain.Account{FullName: strPtr("   "), Email: "neha.s@example.com"}, "neha.s"},
		{"email local part", domain.Account{Email: "neha.s@example.com"}, "neha.s"},
		{"blank business name falls through", domain.Account{BusinessLegalName: strPtr(" "), Email: "b@x.in"}, "b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.acct.DisplayName(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeFullName(t *testing.T) {
	ok := []struct{ in, want string }{
		{"  Asha Verma  ", "Asha Verma"},
		{"\tJosé Núñez\n", "José Núñez"},
		{"李小龍", "李小龍"},
		{strings.Repeat("é", 100), strings.Repeat("é", 100)}, // 100 characters, 200 bytes
	}
	for _, tc := range ok {
		got, err := domain.NormalizeFullName(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeFullName(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	bad := []struct {
		in   string
		want error
	}{
		{"", domain.ErrFullNameEmpty},
		{"   ", domain.ErrFullNameEmpty},
		{strings.Repeat("a", 101), domain.ErrFullNameTooLong},
		{"Asha\nVerma", domain.ErrFullNameInvalid},
		{"Asha\x00", domain.ErrFullNameInvalid},
		{"bad \xff byte", domain.ErrFullNameInvalid},
	}
	for _, tc := range bad {
		if _, err := domain.NormalizeFullName(tc.in); !errors.Is(err, tc.want) {
			t.Errorf("NormalizeFullName(%q) error %v, want %v", tc.in, err, tc.want)
		}
	}
}
