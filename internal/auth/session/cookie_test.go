package session_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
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
		c.Value += "tampered"
		req.AddCookie(c)
	}
	if _, err := session.IDFromRequest(req, session.CookieName, secret); err == nil {
		t.Fatal("expected tampered cookie to fail")
	}
}

func TestSignupBindingRoundTrip(t *testing.T) {
	store, _ := testStore(t)
	id := uuid.New()

	w := httptest.NewRecorder()
	store.SetSignupBinding(w, id)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != session.SignupBindingCookie || !cookies[0].HttpOnly || cookies[0].Path != "/api/v1/auth" {
		t.Fatalf("unexpected cookie: %+v", cookies)
	}

	req := httptest.NewRequest("POST", "/api/v1/auth/verify-otp", nil)
	req.AddCookie(cookies[0])
	got, ok := store.SignupBinding(req)
	if !ok || got != id {
		t.Fatalf("binding: %v %v", got, ok)
	}

	tampered := httptest.NewRequest("POST", "/", nil)
	tampered.AddCookie(&http.Cookie{Name: session.SignupBindingCookie, Value: cookies[0].Value + "x"})
	if _, ok := store.SignupBinding(tampered); ok {
		t.Fatal("tampered binding accepted")
	}

	// A signed session cookie value is not a binding (different prefix).
	sw := httptest.NewRecorder()
	session.SetCookie(sw, uuid.New().String(), store.CookieConfig(), "test-secret-at-least-32-characters-long")
	swapped := httptest.NewRequest("POST", "/", nil)
	swapped.AddCookie(&http.Cookie{Name: session.SignupBindingCookie, Value: sw.Result().Cookies()[0].Value})
	if _, ok := store.SignupBinding(swapped); ok {
		t.Fatal("session cookie accepted as signup binding")
	}

	cw := httptest.NewRecorder()
	store.ClearSignupBinding(cw)
	if c := cw.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Fatalf("clear did not expire the cookie: %+v", c)
	}
}
