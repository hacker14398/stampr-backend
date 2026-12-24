// Package me serves the authenticated account's own resources under
// /api/v1/me (spec §5.3). All routes assume session.RequireAuth ran upstream.
package me

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/profile"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// Handler serves /api/v1/me routes.
type Handler struct {
	accounts repo.AccountRepo
	profile  *profile.Service
}

// NewHandler returns the me handler.
func NewHandler(accounts repo.AccountRepo, profileSvc *profile.Service) *Handler {
	return &Handler{accounts: accounts, profile: profileSvc}
}

// Routes mounts the /me endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.Get)
	r.Patch("/", h.Patch)
	r.Post("/email/verify", h.VerifyEmail)
	return r
}

type businessDetails struct {
	LegalName string `json:"legal_name,omitempty"`
	GSTIN     string `json:"gstin,omitempty"`
	PAN       string `json:"pan,omitempty"`
}

type meResponse struct {
	AccountID       string           `json:"account_id"`
	AccountType     string           `json:"account_type"`
	Email           string           `json:"email"`
	Phone           string           `json:"phone"`
	FullName        *string          `json:"full_name"`    // null when not set
	DisplayName     string           `json:"display_name"` // always present (Account.DisplayName)
	EmailVerified   bool             `json:"email_verified"`
	PhoneVerified   bool             `json:"phone_verified"`
	BusinessDetails *businessDetails `json:"business_details"`
	CreatedAt       string           `json:"created_at"`
}

// Get handles GET /api/v1/me.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		// RequireAuth should prevent this; guard defensively.
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	account, err := h.accounts.GetByID(r.Context(), accountID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	pending, err := h.profile.PendingEmailChange(r.Context(), accountID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	resp := getResponse{meResponse: toMeResponse(account), EmailChangePending: pending != ""}
	if pending != "" {
		resp.PendingEmail = &pending
	}
	response.WriteJSON(w, http.StatusOK, resp)
}

// getResponse is GET /me: the account plus the state of an email change, so a
// reloaded profile page can still say "waiting for you to confirm".
type getResponse struct {
	meResponse
	// EmailChangePending is true while an unused, unexpired verification token
	// exists for the account.
	EmailChangePending bool `json:"email_change_pending"`
	// PendingEmail is that token's new address; null when nothing is pending.
	PendingEmail *string `json:"pending_email"`
}

func toMeResponse(a *domain.Account) meResponse {
	resp := meResponse{
		AccountID:     a.ID.String(),
		AccountType:   string(a.AccountType),
		Email:         a.Email,
		Phone:         a.Phone,
		FullName:      a.FullName,
		DisplayName:   a.DisplayName(),
		EmailVerified: a.EmailVerifiedAt != nil,
		PhoneVerified: a.PhoneVerifiedAt != nil,
		CreatedAt:     a.CreatedAt.UTC().Format(time.RFC3339),
	}
	if a.AccountType == domain.AccountTypeBusiness {
		bd := &businessDetails{}
		if a.BusinessLegalName != nil {
			bd.LegalName = *a.BusinessLegalName
		}
		if a.BusinessGSTIN != nil {
			bd.GSTIN = *a.BusinessGSTIN
		}
		if a.BusinessPAN != nil {
			bd.PAN = *a.BusinessPAN
		}
		resp.BusinessDetails = bd
	}
	return resp
}

type patchRequest struct {
	Email *string `json:"email" validate:"omitempty,email"`
	// FullName is raw so an explicit null (clear; business accounts only) can
	// be told apart from an omitted field.
	FullName        json.RawMessage `json:"full_name"`
	BusinessAddress json.RawMessage `json:"business_address"`
}

type patchResponse struct {
	meResponse
	// EmailChangePending is true while a verification token mailed to a new
	// address is unused and unexpired (started by this request or an earlier
	// one); the account email only switches once it is confirmed.
	EmailChangePending bool `json:"email_change_pending"`
	// PendingEmail is omitted when nothing is pending (shape unchanged since
	// Phase 0; GET /me sends null instead).
	PendingEmail string `json:"pending_email,omitempty"`
}

// Patch handles PATCH /api/v1/me. It edits the limited self-service fields
// (email — verify-before-switch; full_name; business_address). The body must
// contain at least one of those fields.
func (h *Handler) Patch(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req patchRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	in := profile.UpdateInput{Email: req.Email}
	if req.FullName != nil {
		in.SetFullName = true
		if string(req.FullName) != "null" {
			var name string
			if err := json.Unmarshal(req.FullName, &name); err != nil {
				handlers.WriteAPIError(w, r, apierr.ValidationFailed(
					"full_name must be a string or null",
					[]apierr.FieldDetail{{Field: "full_name", Issue: "must be a string or null"}}))
				return
			}
			in.FullName = &name
		}
	}
	if req.BusinessAddress != nil {
		var addr map[string]any
		if err := json.Unmarshal(req.BusinessAddress, &addr); err != nil {
			handlers.WriteAPIError(w, r, apierr.ValidationFailed(
				"business_address must be a JSON object",
				[]apierr.FieldDetail{{Field: "business_address", Issue: "must be an object"}}))
			return
		}
		in.BusinessAddress = addr
		in.SetBusinessAddress = true
	}

	if in.Email == nil && !in.SetFullName && !in.SetBusinessAddress {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("no updatable fields provided", nil))
		return
	}

	res, err := h.profile.Update(r.Context(), accountID, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, patchResponse{
		meResponse:         toMeResponse(res.Account),
		EmailChangePending: res.EmailChangePending,
		PendingEmail:       res.PendingEmail,
	})
}

type verifyEmailRequest struct {
	Token string `json:"token" validate:"required"`
}

// VerifyEmail handles POST /api/v1/me/email/verify. It completes a pending email
// change by consuming the token mailed to the new address.
func (h *Handler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req verifyEmailRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	account, err := h.profile.ConfirmEmailChange(r.Context(), accountID, req.Token)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, toMeResponse(account))
}
