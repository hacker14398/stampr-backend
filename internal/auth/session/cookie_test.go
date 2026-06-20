package session_test

import (
	"net/http/httptest"
	"testing"

	"github.com/itachi47/stampr-backend/internal/auth/session"
)

func TestCookieRoundTrip(t *testing.T) {
	const secret = "test-secret-at-least-32-characters-long"
	cfg := session.DefaultCookieConfig(session.CookieName, "", false, session.DefaultTTL)

	w := httptest.NewRecorder()
	session.SetCookie(w, "sess-id-abc", cfg, secret)

	req := httptest.NewRequest("GET", "/", nil)
	for _, c := range w.Result().Cookies() {
		req.AddCookie(c)
	}

	id, err := session.IDFromRequest(req, session.CookieName, secret)
	if err != nil || id != "sess-id-abc" {
		t.Fatalf("got id %q err %v", id, err)
	}
}

func TestCookieRejectTampered(t *testing.T) {
	const secret = "test-secret-at-least-32-characters-long"
	cfg := session.DefaultCookieConfig(session.CookieName, "", false, session.DefaultTTL)

	w := httptest.NewRecorder()
	session.SetCookie(w, "sess-id", cfg, secret)
	req := httptest.NewRequest("GET", "/", nil)
	for _, c := range w.Result().Cookies() {
		c.Value = c.Value + "tampered"
		req.AddCookie(c)
	}
	if _, err := session.IDFromRequest(req, session.CookieName, secret); err == nil {
		t.Fatal("expected tampered cookie to fail")
	}
}
