// Package applicants serves the authenticated account's applicants under
// /api/v1/me/applicants (spec §5.3). All routes assume session.RequireAuth ran
// upstream. Responses never include the full passport number — only last4.
package applicants

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/applicant"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
)

const dateLayout = "2006-01-02"

// Handler serves /api/v1/me/applicants routes.
type Handler struct {
	svc *applicant.Service
}

// NewHandler returns the applicants handler.
func NewHandler(svc *applicant.Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the applicants endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.Get)
	r.Patch("/{id}", h.Update)
	r.Delete("/{id}", h.Delete)
	return r
}

type applicantResponse struct {
	ID                     string         `json:"id"`
	FirstName              string         `json:"first_name"`
	MiddleName             *string        `json:"middle_name,omitempty"`
	LastName               string         `json:"last_name"`
	DateOfBirth            string         `json:"date_of_birth"`
	Gender                 string         `json:"gender"`
	Nationality            string         `json:"nationality"`
	PassportNumberLast4    *string        `json:"passport_number_last4,omitempty"`
	PassportExpiryDate     *string        `json:"passport_expiry_date,omitempty"`
	PassportIssuingCountry *string        `json:"passport_issuing_country,omitempty"`
	Phone                  *string        `json:"phone,omitempty"`
	Email                  *string        `json:"email,omitempty"`
	Address                map[string]any `json:"address,omitempty"`
	CreatedAt              string         `json:"created_at"`
	UpdatedAt              string         `json:"updated_at"`
}

func toResponse(a *domain.Applicant) applicantResponse {
	resp := applicantResponse{
		ID:                     a.ID.String(),
		FirstName:              a.FirstName,
		MiddleName:             a.MiddleName,
		LastName:               a.LastName,
		DateOfBirth:            a.DateOfBirth.Format(dateLayout),
		Gender:                 string(a.Gender),
		Nationality:            a.Nationality,
		PassportNumberLast4:    a.PassportNumberLast4,
		PassportIssuingCountry: a.PassportIssuingCountry,
		Phone:                  a.Phone,
		Email:                  a.Email,
		Address:                a.Address,
		CreatedAt:              a.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:              a.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if a.PassportExpiryDate != nil {
		s := a.PassportExpiryDate.Format(dateLayout)
		resp.PassportExpiryDate = &s
	}
	return resp
}

type createApplicantRequest struct {
	FirstName              string         `json:"first_name" validate:"required"`
	MiddleName             *string        `json:"middle_name"`
	LastName               string         `json:"last_name" validate:"required"`
	DateOfBirth            string         `json:"date_of_birth" validate:"required,datetime=2006-01-02"`
	Gender                 string         `json:"gender" validate:"required,oneof=male female other"`
	Nationality            string         `json:"nationality" validate:"required,len=3,alpha"`
	PassportNumber         *string        `json:"passport_number" validate:"omitempty,min=5,max=20,alphanum"`
	PassportExpiryDate     *string        `json:"passport_expiry_date" validate:"omitempty,datetime=2006-01-02"`
	PassportIssuingCountry *string        `json:"passport_issuing_country" validate:"omitempty,len=3,alpha"`
	Phone                  *string        `json:"phone" validate:"omitempty,e164"`
	Email                  *string        `json:"email" validate:"omitempty,email"`
	Address                map[string]any `json:"address"`
}

// Create handles POST /api/v1/me/applicants.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req createApplicantRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	dob, _ := time.Parse(dateLayout, req.DateOfBirth) // format already validated
	in := applicant.CreateInput{
		FirstName:              req.FirstName,
		MiddleName:             req.MiddleName,
		LastName:               req.LastName,
		DateOfBirth:            dob,
		Gender:                 domain.Gender(req.Gender),
		Nationality:            strings.ToUpper(req.Nationality),
		PassportNumber:         req.PassportNumber,
		PassportIssuingCountry: upperPtr(req.PassportIssuingCountry),
		Phone:                  req.Phone,
		Email:                  req.Email,
		Address:                req.Address,
	}
	if req.PassportExpiryDate != nil {
		exp, _ := time.Parse(dateLayout, *req.PassportExpiryDate)
		in.PassportExpiryDate = &exp
	}

	a, err := h.svc.Create(r.Context(), accountID, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusCreated, toResponse(a))
}

// List handles GET /api/v1/me/applicants.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	list, err := h.svc.List(r.Context(), accountID)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	out := make([]applicantResponse, 0, len(list))
	for _, a := range list {
		out = append(out, toResponse(a))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"applicants": out})
}

// Get handles GET /api/v1/me/applicants/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := h.scope(w, r)
	if !ok {
		return
	}

	a, err := h.svc.Get(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toResponse(a))
}

type updateApplicantRequest struct {
	FirstName              *string        `json:"first_name" validate:"omitempty,min=1"`
	MiddleName             *string        `json:"middle_name"`
	LastName               *string        `json:"last_name" validate:"omitempty,min=1"`
	DateOfBirth            *string        `json:"date_of_birth" validate:"omitempty,datetime=2006-01-02"`
	Gender                 *string        `json:"gender" validate:"omitempty,oneof=male female other"`
	Nationality            *string        `json:"nationality" validate:"omitempty,len=3,alpha"`
	PassportNumber         *string        `json:"passport_number" validate:"omitempty,min=5,max=20,alphanum"`
	PassportExpiryDate     *string        `json:"passport_expiry_date" validate:"omitempty,datetime=2006-01-02"`
	PassportIssuingCountry *string        `json:"passport_issuing_country" validate:"omitempty,len=3,alpha"`
	Phone                  *string        `json:"phone" validate:"omitempty,e164"`
	Email                  *string        `json:"email" validate:"omitempty,email"`
	Address                map[string]any `json:"address"`
}

// Update handles PATCH /api/v1/me/applicants/{id}.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := h.scope(w, r)
	if !ok {
		return
	}

	var req updateApplicantRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	in := applicant.UpdateInput{
		FirstName:              req.FirstName,
		MiddleName:             req.MiddleName,
		LastName:               req.LastName,
		PassportNumber:         req.PassportNumber,
		PassportIssuingCountry: upperPtr(req.PassportIssuingCountry),
		Phone:                  req.Phone,
		Email:                  req.Email,
	}
	if req.Nationality != nil {
		in.Nationality = upperPtr(req.Nationality)
	}
	if req.Gender != nil {
		g := domain.Gender(*req.Gender)
		in.Gender = &g
	}
	if req.DateOfBirth != nil {
		dob, _ := time.Parse(dateLayout, *req.DateOfBirth)
		in.DateOfBirth = &dob
	}
	if req.PassportExpiryDate != nil {
		exp, _ := time.Parse(dateLayout, *req.PassportExpiryDate)
		in.PassportExpiryDate = &exp
	}
	if req.Address != nil {
		in.Address = req.Address
		in.SetAddress = true
	}

	a, err := h.svc.Update(r.Context(), accountID, id, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toResponse(a))
}

// Delete handles DELETE /api/v1/me/applicants/{id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := h.scope(w, r)
	if !ok {
		return
	}

	if err := h.svc.Delete(r.Context(), accountID, id); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scope resolves the authenticated account and the {id} path param, writing the
// appropriate error and returning ok=false when either is invalid.
func (h *Handler) scope(w http.ResponseWriter, r *http.Request) (accountID, id uuid.UUID, ok bool) {
	accountID, ok = session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return uuid.Nil, uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid applicant id", nil))
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, id, true
}

// upperPtr returns an upper-cased copy of a non-nil string pointer.
func upperPtr(s *string) *string {
	if s == nil {
		return nil
	}
	u := strings.ToUpper(*s)
	return &u
}
