package me_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/me"
)

// withSession returns a request carrying an authenticated session for accountID.
func withSession(req *http.Request) *http.Request {
	ctx := session.WithSession(req.Context(), &session.Session{ID: "sess", AccountID: uuid.New()})
	return req.WithContext(ctx)
}

func errorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Error.Code
}

func TestPatchRequiresSession(t *testing.T) {
	h := me.NewHandler(nil, nil)

	body := `{"email":"new@example.com"}`
	req := httptest.NewRequest(http.MethodPatch, "/me", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Patch(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestPatchInvalidEmail(t *testing.T) {
	h := me.NewHandler(nil, nil)

	// Bad email fails struct validation before any service call.
	body := `{"email":"not-an-email"}`
	req := withSession(httptest.NewRequest(http.MethodPatch, "/me", bytes.NewBufferString(body)))
	rr := httptest.NewRecorder()
	h.Patch(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestPatchNoFieldsIsValidationError(t *testing.T) {
	h := me.NewHandler(nil, nil)

	// Empty object: nothing to update → validation_failed before any service call.
	body := `{}`
	req := withSession(httptest.NewRequest(http.MethodPatch, "/me", bytes.NewBufferString(body)))
	rr := httptest.NewRecorder()
	h.Patch(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}

func TestVerifyEmailRequiresSession(t *testing.T) {
	h := me.NewHandler(nil, nil)

	body := `{"token":"abc"}`
	req := httptest.NewRequest(http.MethodPost, "/me/email/verify", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.VerifyEmail(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", code)
	}
}

func TestVerifyEmailMissingToken(t *testing.T) {
	h := me.NewHandler(nil, nil)

	body := `{}`
	req := withSession(httptest.NewRequest(http.MethodPost, "/me/email/verify", bytes.NewBufferString(body)))
	rr := httptest.NewRecorder()
	h.VerifyEmail(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	if code := errorCode(t, rr); code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", code)
	}
}
