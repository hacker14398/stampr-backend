package auth

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/itachi47/stampr-backend/internal/auth/login"
	"github.com/itachi47/stampr-backend/internal/auth/otp"
	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/auth/signup"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/handlers"
	"github.com/itachi47/stampr-backend/internal/http/response"
)

// Handler serves /api/v1/auth/* routes.
type Handler struct {
	signup   *signup.Service
	login    *login.Service
	otp      *otp.Service
	sessions *session.Store
}

// NewHandler returns auth HTTP handlers.
func NewHandler(signupSvc *signup.Service, loginSvc *login.Service, otpSvc *otp.Service, sessions *session.Store) *Handler {
	return &Handler{signup: signupSvc, login: loginSvc, otp: otpSvc, sessions: sessions}
}

// Routes mounts auth endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Post("/signup", h.Signup)
	r.Post("/verify-otp", h.VerifyOTP)
	r.Post("/login", h.Login)
	r.Post("/logout", h.Logout)
	return r
}

type consentDTO struct {
	Type    string `json:"type" validate:"required,oneof=processing embassy_sharing marketing_email marketing_sms"`
	Version string `json:"version" validate:"required"`
	Granted bool   `json:"granted"`
}

type signupRequest struct {
	AccountType       string       `json:"account_type" validate:"required,oneof=individual business"`
	Email             string       `json:"email" validate:"required,email"`
	Phone             string       `json:"phone" validate:"required,e164"`
	Password          string       `json:"password" validate:"required,min=8"`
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
func (h *Handler) Signup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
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
		BusinessLegalName: req.BusinessLegalName,
		BusinessGSTIN:     req.BusinessGSTIN,
		BusinessPAN:       req.BusinessPAN,
		Consents:          consents,
		IPAddress:         session.ClientIP(r),
		UserAgent:         r.UserAgent(),
	})
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusCreated, signupResponse{
		AccountID:      result.AccountID.String(),
		PhoneOTPSentAt: result.PhoneOTPSentAt.Format("2006-01-02T15:04:05Z07:00"),
		NextStep:       "verify_phone_otp",
	})
}

type verifyOTPRequest struct {
	Phone   string `json:"phone" validate:"required,e164"`
	Code    string `json:"code" validate:"required,len=6,numeric"`
	Purpose string `json:"purpose" validate:"required,oneof=signup password_change"`
}

type verifyOTPResponse struct {
	Verified  bool   `json:"verified"`
	SessionID string `json:"session_id,omitempty"`
}

// VerifyOTP handles POST /api/v1/auth/verify-otp.
func (h *Handler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var req verifyOTPRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	switch domain.OTPPurpose(req.Purpose) {
	case domain.OTPPurposeSignup:
		h.verifySignupOTP(w, r, req.Phone, req.Code)
	case domain.OTPPurposePasswordChange:
		h.verifyPasswordChangeOTP(w, r, req.Phone, req.Code)
	}
}

func (h *Handler) verifySignupOTP(w http.ResponseWriter, r *http.Request, phone, code string) {
	account, err := h.signup.VerifyPhoneOTP(r.Context(), phone, code)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	sess, err := h.sessions.Create(r.Context(), w, account.ID, session.ClientIP(r), r.UserAgent())
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, verifyOTPResponse{
		Verified:  true,
		SessionID: sess.ID,
	})
}

func (h *Handler) verifyPasswordChangeOTP(w http.ResponseWriter, r *http.Request, phone, code string) {
	if err := h.otp.Verify(r.Context(), phone, domain.OTPPurposePasswordChange, code); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, verifyOTPResponse{Verified: true})
}

type loginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

type loginResponse struct {
	AccountID          string `json:"account_id"`
	AccountType        string `json:"account_type"`
	MustChangePassword bool   `json:"must_change_password"`
}

// Login handles POST /api/v1/auth/login.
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

	if _, err := h.sessions.Create(r.Context(), w, account.ID, session.ClientIP(r), r.UserAgent()); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, loginResponse{
		AccountID:   account.ID.String(),
		AccountType: string(account.AccountType),
		// No force-change mechanism in v1; always false until one exists.
		MustChangePassword: false,
	})
}

// Logout handles POST /api/v1/auth/logout. It is idempotent: a request without
// a valid session still returns 204.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := session.FromContext(r.Context()); ok {
		if err := h.sessions.Delete(r.Context(), sess.ID, w); err != nil {
			handlers.WriteError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
