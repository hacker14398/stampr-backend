package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
)

func TestSignupValidationFailed(t *testing.T) {
	h := auth.NewHandler(auth.Deps{})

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
	h := auth.NewHandler(auth.Deps{})

	body := `{"phone":"123","code":"abc","purpose":"signup"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/verify-otp", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.VerifyOTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestLoginValidationFailed(t *testing.T) {
	h := auth.NewHandler(auth.Deps{})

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
	h := auth.NewHandler(auth.Deps{})

	// No session in context: logout is idempotent and still succeeds.
	req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	rr := httptest.NewRecorder()
	h.Logout(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status: %d", rr.Code)
	}
}

func TestPasswordResetRequestValidationFailed(t *testing.T) {
	h := auth.NewHandler(auth.Deps{})

	body := `{"email":"not-an-email"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/password/reset/request", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.PasswordResetRequest(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestPasswordResetConfirmValidationFailed(t *testing.T) {
	h := auth.NewHandler(auth.Deps{})

	// Missing token; short password — fails before any service call.
	body := `{"new_password":"short"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/password/reset/confirm", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.PasswordResetConfirm(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body %s", rr.Code, rr.Body.String())
	}
}

func TestPasswordChangeRequiresSession(t *testing.T) {
	h := auth.NewHandler(auth.Deps{})

	// Valid body but no session in context → 401 before any service call.
	body := `{"action":"initiate"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/password/change", bytes.NewBufferString(body))
	rr := httptest.NewRecorder()
	h.PasswordChange(rr, req)

	if rr.Code != http.StatusUnauthorized {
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
	if resp.Error.Code != string(apierr.CodeUnauthenticated) {
		t.Fatalf("code: %q", resp.Error.Code)
	}
}

type errorBody struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

func decodeError(t *testing.T, rr *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var body errorBody
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode error envelope: %v (%s)", err, rr.Body.String())
	}
	return body
}

// fakeSignup records calls; resendErr is returned by ResendOTP when set.
// VerifyPhoneOTP succeeds with verified when it is set.
type fakeSignup struct {
	resendErr   error
	resendCalls int
	signupCalls int
	lastInput   signup.Input
	verified    *domain.Account
}

func (f *fakeSignup) Signup(_ context.Context, in signup.Input) (*signup.Result, error) {
	f.signupCalls++
	f.lastInput = in
	return &signup.Result{AccountID: uuid.New(), PhoneOTPSentAt: time.Now()}, nil
}

func (f *fakeSignup) VerifyPhoneOTP(context.Context, string, string, *uuid.UUID) (*domain.Account, error) {
	if f.verified != nil {
		return f.verified, nil
	}
	return nil, apierr.ValidationFailed("invalid OTP code", nil)
}

func (f *fakeSignup) ResendOTP(_ context.Context, _ string, _ domain.OTPPurpose) (*signup.ResendResult, error) {
	f.resendCalls++
	if f.resendErr != nil {
		return nil, f.resendErr
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &signup.ResendResult{OTPSentAt: now, ResendAvailableAt: now.Add(30 * time.Second)}, nil
}

// denyAll is a limiter that is always over its limit.
type denyAll struct{ retry time.Duration }

func (d denyAll) Allow(context.Context, string) (ratelimit.Decision, error) {
	return ratelimit.Decision{Locked: true, RetryAfter: d.retry}, nil
}

func post(h http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

func TestResendOTPReturnsTimestamps(t *testing.T) {
	svc := &fakeSignup{}
	h := auth.NewHandler(auth.Deps{Signup: svc})

	rr := post(h.ResendOTP, "/auth/otp/resend", `{"phone":"+919876543210","purpose":"signup"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	var body map[string]string
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["otp_sent_at"] != "2026-01-02T03:04:05Z" || body["resend_available_at"] != "2026-01-02T03:04:35Z" || len(body) != 2 {
		t.Fatalf("unexpected body: %v", body)
	}
}

func TestResendOTPRateLimited(t *testing.T) {
	svc := &fakeSignup{resendErr: apierr.RateLimited("too many codes", 17*time.Second)}
	h := auth.NewHandler(auth.Deps{Signup: svc})

	rr := post(h.ResendOTP, "/auth/otp/resend", `{"phone":"+919876543210","purpose":"signup"}`)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got != "17" {
		t.Fatalf("Retry-After %q, want 17", got)
	}
	if code := decodeError(t, rr).Error.Code; code != string(apierr.CodeRateLimited) {
		t.Fatalf("code %q", code)
	}
}

func TestResendOTPRejectsPasswordChangePurpose(t *testing.T) {
	svc := &fakeSignup{}
	h := auth.NewHandler(auth.Deps{Signup: svc})
	rr := post(h.ResendOTP, "/auth/otp/resend", `{"phone":"+919876543210","purpose":"password_change"}`)
	if rr.Code != http.StatusBadRequest || svc.resendCalls != 0 {
		t.Fatalf("status %d, calls %d", rr.Code, svc.resendCalls)
	}
}

// M2: password-change codes can no longer be checked (and burned) through
// the public verify-otp endpoint.
func TestVerifyOTPRejectsPasswordChangePurpose(t *testing.T) {
	h := auth.NewHandler(auth.Deps{Signup: &fakeSignup{}})
	rr := post(h.VerifyOTP, "/auth/verify-otp", `{"phone":"+919876543210","code":"123456","purpose":"password_change"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	if code := decodeError(t, rr).Error.Code; code != string(apierr.CodeValidationFailed) {
		t.Fatalf("code %q", code)
	}
}

// H10: every limited route answers 429 rate_limited with Retry-After and the
// standard envelope, before calling its service.
func TestRouteLimitsReturn429(t *testing.T) {
	signupBody := `{"account_type":"individual","email":"a@example.com","phone":"+919876543210","password":"secret123",
		"consents":[{"type":"processing","version":"v1","granted":true}]}`
	cases := []struct {
		name   string
		limits auth.Limits
		call   func(h *auth.Handler) *httptest.ResponseRecorder
	}{
		{"signup", auth.Limits{Signup: denyAll{time.Hour}}, func(h *auth.Handler) *httptest.ResponseRecorder {
			return post(h.Signup, "/auth/signup", signupBody)
		}},
		{"verify-otp", auth.Limits{VerifyOTP: denyAll{time.Hour}}, func(h *auth.Handler) *httptest.ResponseRecorder {
			return post(h.VerifyOTP, "/auth/verify-otp", `{"phone":"+919876543210","code":"123456","purpose":"signup"}`)
		}},
		{"reset-request", auth.Limits{ResetRequest: denyAll{time.Hour}}, func(h *auth.Handler) *httptest.ResponseRecorder {
			return post(h.PasswordResetRequest, "/auth/password/reset/request", `{"email":"a@example.com"}`)
		}},
		{"reset-confirm", auth.Limits{ResetConfirm: denyAll{time.Hour}}, func(h *auth.Handler) *httptest.ResponseRecorder {
			return post(h.PasswordResetConfirm, "/auth/password/reset/confirm", `{"token":"t","new_password":"secret123"}`)
		}},
		{"token-refresh", auth.Limits{TokenRefresh: denyAll{time.Hour}}, func(h *auth.Handler) *httptest.ResponseRecorder {
			return post(h.RefreshToken, "/auth/token/refresh", `{"refresh_token":"srt_x"}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeSignup{}
			// Services other than signup are nil: reaching them would panic.
			h := auth.NewHandler(auth.Deps{Signup: svc, Limits: tc.limits})
			rr := tc.call(h)
			if rr.Code != http.StatusTooManyRequests {
				t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
			}
			if got := rr.Header().Get("Retry-After"); got != strconv.Itoa(3600) {
				t.Fatalf("Retry-After %q", got)
			}
			if code := decodeError(t, rr).Error.Code; code != string(apierr.CodeRateLimited) {
				t.Fatalf("code %q", code)
			}
			if svc.signupCalls != 0 {
				t.Fatal("service called despite the limit")
			}
		})
	}
}
