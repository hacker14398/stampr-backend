package auth_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/http/handlers/auth"
)

func TestSignupValidationFailed(t *testing.T) {
	h := auth.NewHandler(nil, nil, nil, nil)

	body := `{"account_type":"individual","email":"bad","phone":"123","password":"short","consents":[]}`
	req := httptest.NewRequest(http.MethodPost, "/auth/signup", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Signup(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Error.Code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", resp.Error.Code)
	}
}

func TestVerifyOTPValidationFailed(t *testing.T) {
	h := auth.NewHandler(nil, nil, nil, nil)

	body := `{"phone":"123","code":"abc","purpose":"signup"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/verify-otp", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.VerifyOTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestLoginValidationFailed(t *testing.T) {
	h := auth.NewHandler(nil, nil, nil, nil)

	// Missing password and malformed email — fails before any service call.
	body := `{"email":"not-an-email"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.Login(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Error.Code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code: %q", resp.Error.Code)
	}
}

func TestLogoutNoSessionReturns204(t *testing.T) {
	h := auth.NewHandler(nil, nil, nil, nil)

	// No session in context: logout is idempotent and still succeeds.
	req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	rr := httptest.NewRecorder()
	h.Logout(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status: %d", rr.Code)
	}
}
