package weblink_test

import (
	"testing"

	"github.com/hacker14398/stampr-backend/internal/weblink"
)

func TestLinks(t *testing.T) {
	cases := []struct{ base, reset, verify string }{
		{"http://localhost:3000", "http://localhost:3000/reset/confirm?token=abc-_1", "http://localhost:3000/verify-email?token=abc-_1"},
		{"https://stampr.in/", "https://stampr.in/reset/confirm?token=abc-_1", "https://stampr.in/verify-email?token=abc-_1"},
		{" https://stampr.in/app/ ", "https://stampr.in/app/reset/confirm?token=abc-_1", "https://stampr.in/app/verify-email?token=abc-_1"},
	}
	for _, tc := range cases {
		b := weblink.New(tc.base)
		if got := b.PasswordReset("abc-_1"); got != tc.reset {
			t.Errorf("reset(%q) = %q, want %q", tc.base, got, tc.reset)
		}
		if got := b.VerifyEmail("abc-_1"); got != tc.verify {
			t.Errorf("verify(%q) = %q, want %q", tc.base, got, tc.verify)
		}
	}
	// Characters outside base64url are escaped, so a token can never break
	// out of the query string.
	if got := weblink.New("https://x.in").PasswordReset("a b&c=d"); got != "https://x.in/reset/confirm?token=a+b%26c%3Dd" {
		t.Errorf("escaping: %q", got)
	}
}
