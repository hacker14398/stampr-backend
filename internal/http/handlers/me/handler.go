// Package me serves the authenticated account's own resources under
// /api/v1/me (spec §5.3). All routes assume session.RequireAuth ran upstream.
package me

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/http/handlers"
	"github.com/itachi47/stampr-backend/internal/http/response"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// Handler serves /api/v1/me routes.
type Handler struct {
	accounts repo.AccountRepo
}

// NewHandler returns the me handler.
func NewHandler(accounts repo.AccountRepo) *Handler {
	return &Handler{accounts: accounts}
}

// Routes mounts the /me endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.Get)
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

	response.WriteJSON(w, http.StatusOK, toMeResponse(account))
}

func toMeResponse(a *domain.Account) meResponse {
	resp := meResponse{
		AccountID:     a.ID.String(),
		AccountType:   string(a.AccountType),
		Email:         a.Email,
		Phone:         a.Phone,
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
