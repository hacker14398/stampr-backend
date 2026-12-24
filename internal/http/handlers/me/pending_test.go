package me_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// GET /me reports an email change waiting for confirmation (Phase 1 contract
// addendum): email_change_pending plus pending_email, which is null (present,
// not omitted) when nothing is pending.
func TestGetMePendingEmailChange(t *testing.T) {
	name := "Asha Rani Verma"
	acct := individual(&name)
	h, _, tokens := newMeWithTokens(acct)

	get := func() map[string]any {
		t.Helper()
		rr := httptest.NewRecorder()
		h.Get(rr, asAccount(httptest.NewRequest(http.MethodGet, "/", nil), acct.ID))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /me = %d %s", rr.Code, rr.Body.String())
		}
		return meBody(t, rr)
	}

	body := get()
	if body["email_change_pending"] != false {
		t.Fatalf("email_change_pending = %v, want false", body["email_change_pending"])
	}
	if v, ok := body["pending_email"]; !ok || v != nil {
		t.Fatalf("pending_email = %v (present %v), want null", v, ok)
	}

	now := time.Now()
	used := now
	tokens.rows = []domain.EmailVerificationToken{
		{AccountID: acct.ID, NewEmail: "expired@example.com", ExpiresAt: now.Add(-time.Minute)},
		{AccountID: acct.ID, NewEmail: "used@example.com", ExpiresAt: now.Add(time.Hour), ConsumedAt: &used},
	}
	if body := get(); body["email_change_pending"] != false || body["pending_email"] != nil {
		t.Fatalf("expired/used tokens must not count as pending: %v", body)
	}

	tokens.rows = append(tokens.rows, domain.EmailVerificationToken{
		AccountID: acct.ID, NewEmail: "asha.new@example.com", ExpiresAt: now.Add(20 * time.Minute),
	})
	body = get()
	if body["email_change_pending"] != true || body["pending_email"] != "asha.new@example.com" {
		t.Fatalf("pending change not reported: %v", body)
	}
	if body["email"] != acct.Email {
		t.Fatalf("email = %v, want the current address %q until confirmed", body["email"], acct.Email)
	}
}

func TestGetMePendingLookupFailureIs500(t *testing.T) {
	acct := individual(nil)
	h, _, tokens := newMeWithTokens(acct)
	tokens.err = errors.New("db down")

	rr := httptest.NewRecorder()
	h.Get(rr, asAccount(httptest.NewRequest(http.MethodGet, "/", nil), acct.ID))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("GET /me = %d, want 500", rr.Code)
	}
}

// A PATCH that does not touch the email still reports a change started
// earlier, so GET and PATCH agree on the pending state.
func TestPatchReportsEarlierPendingChange(t *testing.T) {
	name := "Asha Rani Verma"
	acct := individual(&name)
	h, _, tokens := newMeWithTokens(acct)

	patch := func() map[string]any {
		t.Helper()
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"full_name":"Asha Verma"}`))
		req.Header.Set("Content-Type", "application/json")
		h.Patch(rr, asAccount(req, acct.ID))
		if rr.Code != http.StatusOK {
			t.Fatalf("PATCH /me = %d %s", rr.Code, rr.Body.String())
		}
		return meBody(t, rr)
	}

	body := patch()
	if body["email_change_pending"] != false {
		t.Fatalf("email_change_pending = %v, want false", body["email_change_pending"])
	}
	if _, ok := body["pending_email"]; ok {
		t.Fatalf("PATCH keeps omitting pending_email when nothing is pending: %v", body)
	}

	tokens.rows = append(tokens.rows, domain.EmailVerificationToken{
		AccountID: acct.ID, NewEmail: "asha.new@example.com", ExpiresAt: time.Now().Add(20 * time.Minute),
	})
	body = patch()
	if body["email_change_pending"] != true || body["pending_email"] != "asha.new@example.com" {
		t.Fatalf("earlier pending change not reported: %v", body)
	}
	if body["full_name"] != "Asha Verma" {
		t.Fatalf("full_name = %v", body["full_name"])
	}
}
