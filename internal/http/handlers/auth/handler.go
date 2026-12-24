package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/auth/token"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/observability"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
)

// SignupService is the signup and phone-verification flow. *signup.Service
// satisfies it.
type SignupService interface {
	Signup(ctx context.Context, in signup.Input) (*signup.Result, error)
	VerifyPhoneOTP(ctx context.Context, phone, code string, expectAccount *uuid.UUID) (*domain.Account, error)
	ResendOTP(ctx context.Context, phone string, purpose domain.OTPPurpose) (*signup.ResendResult, error)
}

// LoginService authenticates by email and password. *login.Service satisfies it.
type LoginService interface {
	Login(ctx context.Context, email, plainPassword, ip string) (*domain.Account, error)
}

// PasswordResetService runs forgot-password. *passwordreset.Service satisfies it.
type PasswordResetService interface {
	Request(ctx context.Context, email string) error
	Confirm(ctx context.Context, token, newPassword string) error
}

// PasswordChangeService runs the authenticated password change.
// *passwordchange.Service satisfies it.
type PasswordChangeService interface {
	Initiate(ctx context.Context, accountID uuid.UUID) (time.Time, error)
	Confirm(ctx context.Context, accountID uuid.UUID, currentPassword, newPassword, otpCode, keepSessionID string) error
}

// TokenService issues, rotates and revokes the mobile apps' bearer tokens.
// *token.Store satisfies it.
type TokenService interface {
	Issue(ctx context.Context, accountID uuid.UUID, ip, userAgent string) (*token.Pair, error)
	Refresh(ctx context.Context, refreshToken string) (*token.Pair, error)
	Revoke(ctx context.Context, loginID string) error
}

// ClientHeader selects the login mode: "mobile" makes verify-otp and login
// return bearer tokens instead of setting the session cookie (Phase 1
// contract §2).
const ClientHeader = "X-Stampr-Client"

// isMobile reports whether the request asked for token mode.
func isMobile(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(ClientHeader)), "mobile")
}

// Limits are the per-route request limits from spec §9.7 (H10). A nil limiter
// means unlimited. OTP sends (signup, resend, password-change initiate) are
// further capped per phone inside the OTP service.
type Limits struct {
	Signup       ratelimit.Allower // POST /auth/signup: 3 per hour per IP
	VerifyOTP    ratelimit.Allower // POST /auth/verify-otp: 10 per hour per phone
	ResetRequest ratelimit.Allower // POST /auth/password/reset/request: 3 per hour per IP+email
	ResetConfirm ratelimit.Allower // POST /auth/password/reset/confirm: 5 per 15 min per IP
	TokenRefresh ratelimit.Allower // POST /auth/token/refresh: 30 per minute per IP
}

// Deps are the handler's collaborators.
type Deps struct {
	Signup         SignupService
	Login          LoginService
	PasswordReset  PasswordResetService
	PasswordChange PasswordChangeService
	Sessions       *session.Store
	Tokens         TokenService
	Limits         Limits
}

// Handler serves /api/v1/auth/* routes.
type Handler struct {
	signup   SignupService
	login    LoginService
	pwReset  PasswordResetService
	pwChange PasswordChangeService
	sessions *session.Store
	tokens   TokenService
	limits   Limits
}

// NewHandler returns auth HTTP handlers.
func NewHandler(d Deps) *Handler {
	return &Handler{
		signup:   d.Signup,
		login:    d.Login,
		pwReset:  d.PasswordReset,
		pwChange: d.PasswordChange,
		sessions: d.Sessions,
		tokens:   d.Tokens,
		limits:   d.Limits,
	}
}

// Routes mounts auth endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Post("/signup", h.Signup)
	r.Post("/verify-otp", h.VerifyOTP)
	r.Post("/otp/resend", h.ResendOTP)
	r.Post("/login", h.Login)
	r.Post("/logout", h.Logout)
	r.Post("/token/refresh", h.RefreshToken)
	r.Post("/password/reset/request", h.PasswordResetRequest)
	r.Post("/password/reset/confirm", h.PasswordResetConfirm)

	// Changing a password requires an authenticated session.
	r.Group(func(r chi.Router) {
		r.Use(session.RequireAuth(h.sessions))
		r.Post("/password/change", h.PasswordChange)
	})
	return r
}

// allow applies one per-route limit. It returns false after writing the 429
// rate_limited envelope with Retry-After. A limiter error fails open (logged):
// these limits protect against abuse, and a Redis outage already breaks
// sessions loudly; the OTP send budget, which guards SMS spend, fails closed.
func (h *Handler) allow(w http.ResponseWriter, r *http.Request, lim ratelimit.Allower, key string) bool {
	if lim == nil {
		return true
	}
	dec, err := lim.Allow(r.Context(), key)
	if err != nil {
		observability.LoggerFrom(r.Context()).Warn("rate limiter unavailable; allowing request", "err", err)
		return true
	}
	if dec.Locked {
		handlers.WriteAPIError(w, r, apierr.RateLimited("too many requests; try again later", dec.RetryAfter))
		return false
	}
	return true
}

type consentDTO struct {
	Type    string `json:"type" validate:"required,oneof=processing embassy_sharing marketing_email marketing_sms cookies_non_essential"`
	Version string `json:"version" validate:"required"`
	Granted bool   `json:"granted"`
}

type signupRequest struct {
	AccountType       string       `json:"account_type" validate:"required,oneof=individual business"`
	Email             string       `json:"email" validate:"required,email"`
	Phone             string       `json:"phone" validate:"required,e164"`
	Password          string       `json:"password" validate:"required,min=8"`
	FullName          *string      `json:"full_name"` // rules checked by the signup service
	BusinessLegalName *string      `json:"business_legal_name"`
	BusinessGSTIN     *string      `json:"business_gstin"`
	BusinessPAN       *string      `json:"business_pan"`
	Consents          []consentDTO `json:"consents" validate:"required,min=1,dive"`
}

type signupResponse struct {
	AccountID      string `json:"account_id"`
	PhoneOTPSentAt string `json:"phone_otp_sent_at"`
	NextStep       string `json:"next_step"`
}

// Signup handles POST /api/v1/auth/signup.
//
// On success it also sets the signup_binding cookie, which ties the new
// account to this browser for the verify-otp step.
func (h *Handler) Signup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	ip := session.ClientIP(r)
	if !h.allow(w, r, h.limits.Signup, ip) {
		return
	}

	consents := make([]signup.ConsentInput, len(req.Consents))
	for i, c := range req.Consents {
		consents[i] = signup.ConsentInput{
			Type:    domain.ConsentType(c.Type),
			Version: c.Version,
			Granted: c.Granted,
		}
	}

	result, err := h.signup.Signup(r.Context(), signup.Input{
		AccountType:       domain.AccountType(req.AccountType),
		Email:             req.Email,
		Phone:             req.Phone,
		PlainPassword:     req.Password,
		FullName:          req.FullName,
		BusinessLegalName: req.BusinessLegalName,
		BusinessGSTIN:     req.BusinessGSTIN,
		BusinessPAN:       req.BusinessPAN,
		Consents:          consents,
		IPAddress:         ip,
		UserAgent:         r.UserAgent(),
	})
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	if h.sessions != nil {
		h.sessions.SetSignupBinding(w, result.AccountID)
	}
	response.WriteJSON(w, http.StatusCreated, signupResponse{
		AccountID:      result.AccountID.String(),
		PhoneOTPSentAt: result.PhoneOTPSentAt.Format(time.RFC3339),
		NextStep:       "verify_phone_otp",
	})
}

type verifyOTPRequest struct {
	Phone string `json:"phone" validate:"required,e164"`
	Code  string `json:"code" validate:"required,len=6,numeric"`
	// Only signup is verified here. A password-change code is checked inside
	// POST /auth/password/change (confirm), which requires a session (M2).
	Purpose string `json:"purpose" validate:"required,oneof=signup"`
}

type verifyOTPResponse struct {
	Verified bool `json:"verified"`
	*tokenBody
}

// tokenBody is the token half of a mobile-mode response (contract §2). It is
// embedded by pointer, so web responses (nil) carry none of these fields.
type tokenBody struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
}

func newTokenBody(p *token.Pair) *tokenBody {
	return &tokenBody{
		AccessToken:  p.AccessToken,
		RefreshToken: p.RefreshToken,
		TokenType:    token.Type,
		ExpiresIn:    int(p.ExpiresIn / time.Second),
	}
}

// startLogin signs the account in after a successful verify-otp or login: a
// token pair for a mobile client (returned, no cookie), otherwise the session
// cookie (written to w, nil returned).
func (h *Handler) startLogin(w http.ResponseWriter, r *http.Request, accountID uuid.UUID) (*tokenBody, error) {
	if isMobile(r) {
		if h.tokens == nil {
			return nil, apierr.Internal(errors.New("token mode requested but no token service is wired"))
		}
		pair, err := h.tokens.Issue(r.Context(), accountID, session.ClientIP(r), r.UserAgent())
		if err != nil {
			return nil, err
		}
		return newTokenBody(pair), nil
	}
	if _, err := h.sessions.Create(r.Context(), w, accountID, session.ClientIP(r), r.UserAgent()); err != nil {
		return nil, err
	}
	return nil, nil
}

// VerifyOTP handles POST /api/v1/auth/verify-otp (purpose signup): it marks
// the phone verified and logs the account in, with the session cookie or, for
// X-Stampr-Client: mobile, a bearer token pair in the body.
func (h *Handler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var req verifyOTPRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	if !h.allow(w, r, h.limits.VerifyOTP, req.Phone) {
		return
	}

	var expect *uuid.UUID
	if h.sessions != nil {
		if id, ok := h.sessions.SignupBinding(r); ok {
			expect = &id
		}
	}
	account, err := h.signup.VerifyPhoneOTP(r.Context(), req.Phone, req.Code, expect)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	tokens, err := h.startLogin(w, r, account.ID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	h.sessions.ClearSignupBinding(w)

	response.WriteJSON(w, http.StatusOK, verifyOTPResponse{Verified: true, tokenBody: tokens})
}

type resendOTPRequest struct {
	Phone   string `json:"phone" validate:"required,e164"`
	Purpose string `json:"purpose" validate:"required,oneof=signup"`
}

type resendOTPResponse struct {
	OTPSentAt         string `json:"otp_sent_at"`
	ResendAvailableAt string `json:"resend_available_at"`
}

// ResendOTP handles POST /api/v1/auth/otp/resend. It answers 200 with the same
// body whether or not the phone has a pending signup (no enumeration), or 429
// rate_limited with Retry-After inside the 30 s cooldown or past 5 sends per
// phone per hour.
func (h *Handler) ResendOTP(w http.ResponseWriter, r *http.Request) {
	var req resendOTPRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	res, err := h.signup.ResendOTP(r.Context(), req.Phone, domain.OTPPurpose(req.Purpose))
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, resendOTPResponse{
		OTPSentAt:         res.OTPSentAt.Format(time.RFC3339),
		ResendAvailableAt: res.ResendAvailableAt.Format(time.RFC3339),
	})
}

type loginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

type loginResponse struct {
	AccountID          string `json:"account_id"`
	AccountType        string `json:"account_type"`
	MustChangePassword bool   `json:"must_change_password"`
	*tokenBody
}

// Login handles POST /api/v1/auth/login. Throttling (5 failures per 15 min per
// email+IP and per email) lives in the login service. With X-Stampr-Client:
// mobile the body also carries a bearer token pair and no cookie is set.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	account, err := h.login.Login(r.Context(), req.Email, req.Password, session.ClientIP(r))
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	tokens, err := h.startLogin(w, r, account.ID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, loginResponse{
		AccountID:   account.ID.String(),
		AccountType: string(account.AccountType),
		// No force-change mechanism in v1; always false until one exists.
		MustChangePassword: false,
		tokenBody:          tokens,
	})
}

// Logout handles POST /api/v1/auth/logout. With a bearer token it revokes that
// login (its access and refresh tokens); with the cookie it deletes the
// session and clears the cookie. It is idempotent: a request without a valid
// login still returns 204.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := session.FromContext(r.Context()); ok {
		var err error
		if sess.IsBearer() {
			err = h.tokens.Revoke(r.Context(), sess.ID)
		} else {
			err = h.sessions.Delete(r.Context(), sess.ID, w)
		}
		if err != nil {
			handlers.WriteError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
}

// RefreshToken handles POST /api/v1/auth/token/refresh (contract §3): it
// exchanges a refresh token for a new pair and retires the old one. Unknown,
// expired, retired or revoked tokens get 401 invalid_refresh_token; a retired
// token presented again also revokes its whole login. Limited per IP.
func (h *Handler) RefreshToken(w http.ResponseWriter, r *http.Request) {
	var req refreshTokenRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	if !h.allow(w, r, h.limits.TokenRefresh, session.ClientIP(r)) {
		return
	}
	pair, err := h.tokens.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		if errors.Is(err, token.ErrReused) && pair != nil {
			observability.LoggerFrom(r.Context()).Warn("refresh token reused; login revoked",
				"account_id", pair.AccountID.String(), "login_id", pair.LoginID)
		}
		if errors.Is(err, token.ErrInvalid) {
			handlers.WriteAPIError(w, r, apierr.InvalidRefreshToken(""))
			return
		}
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, newTokenBody(pair))
}

type passwordResetRequestRequest struct {
	Email string `json:"email" validate:"required,email"`
}

// PasswordResetRequest handles POST /api/v1/auth/password/reset/request. It
// always returns 200 {sent:true}: the lookup and mail happen after the
// response, so nothing reveals whether the email exists.
func (h *Handler) PasswordResetRequest(w http.ResponseWriter, r *http.Request) {
	var req passwordResetRequestRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	key := session.ClientIP(r) + "|" + strings.ToLower(strings.TrimSpace(req.Email))
	if !h.allow(w, r, h.limits.ResetRequest, key) {
		return
	}

	if err := h.pwReset.Request(r.Context(), req.Email); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]bool{"sent": true})
}

type passwordResetConfirmRequest struct {
	Token       string `json:"token" validate:"required"`
	NewPassword string `json:"new_password" validate:"required,min=8"`
}

// PasswordResetConfirm handles POST /api/v1/auth/password/reset/confirm.
func (h *Handler) PasswordResetConfirm(w http.ResponseWriter, r *http.Request) {
	var req passwordResetConfirmRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	if !h.allow(w, r, h.limits.ResetConfirm, session.ClientIP(r)) {
		return
	}

	if err := h.pwReset.Confirm(r.Context(), req.Token, req.NewPassword); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]bool{"reset": true})
}

type passwordChangeRequest struct {
	Action          string `json:"action" validate:"required,oneof=initiate confirm"`
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
	OTPCode         string `json:"otp_code"`
}

// PasswordChange handles POST /api/v1/auth/password/change. It is two-step,
// discriminated by the action field: "initiate" sends an OTP to the verified
// phone (rate limited by the phone's OTP send budget); "confirm" sets the new
// password.
func (h *Handler) PasswordChange(w http.ResponseWriter, r *http.Request) {
	var req passwordChangeRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	sess, ok := session.FromContext(r.Context())
	if !ok {
		handlers.WriteError(w, r, apierr.Unauthenticated(""))
		return
	}

	switch req.Action {
	case "initiate":
		sentAt, err := h.pwChange.Initiate(r.Context(), sess.AccountID)
		if err != nil {
			handlers.WriteError(w, r, err)
			return
		}
		response.WriteJSON(w, http.StatusOK, map[string]string{
			"otp_sent_at": sentAt.Format(time.RFC3339),
		})
	case "confirm":
		if req.CurrentPassword == "" || req.NewPassword == "" || req.OTPCode == "" {
			handlers.WriteError(w, r, apierr.ValidationFailed(
				"current_password, new_password and otp_code are required to confirm", nil))
			return
		}
		if err := h.pwChange.Confirm(r.Context(), sess.AccountID, req.CurrentPassword, req.NewPassword, req.OTPCode, sess.ID); err != nil {
			handlers.WriteError(w, r, err)
			return
		}
		response.WriteJSON(w, http.StatusOK, map[string]bool{"changed": true})
	}
}
