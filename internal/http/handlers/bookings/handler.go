// Package bookings serves the authenticated account's booking lifecycle under
// /api/v1/bookings and /api/v1/applications (spec §5.6). All routes assume
// session.RequireAuth ran upstream.
package bookings

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/booking"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
)

// Handler serves booking and application routes.
type Handler struct {
	svc *booking.Service
}

// NewHandler returns the bookings handler.
func NewHandler(svc *booking.Service) *Handler {
	return &Handler{svc: svc}
}

// BookingRoutes mounts /bookings.
func (h *Handler) BookingRoutes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.Get)
	r.Patch("/{id}", h.Update)
	r.Delete("/{id}", h.Cancel)
	r.Get("/{id}/applications", h.ListApplications)
	return r
}

// ApplicationRoutes mounts /applications.
func (h *Handler) ApplicationRoutes() chi.Router {
	r := chi.NewRouter()
	r.Get("/{id}", h.GetApplication)
	r.Get("/{id}/status-history", h.StatusHistory)
	r.Get("/{id}/preview", h.Preview)
	return r
}

type createBookingRequest struct {
	DestinationCountryCode string   `json:"destination_country_code" validate:"required,len=3,alpha"`
	VisaTypeID             string   `json:"visa_type_id" validate:"required,uuid"`
	ProcessingSpeed        string   `json:"processing_speed" validate:"required,oneof=normal express super_express"`
	ValidityLabel          *string  `json:"validity_label"`
	EntryType              *string  `json:"entry_type" validate:"omitempty,oneof=single multiple"`
	ApplicantIDs           []string `json:"applicant_ids" validate:"required,min=1,dive,uuid"`
}

// Create handles POST /api/v1/bookings.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req createBookingRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	visaTypeID, _ := uuid.Parse(req.VisaTypeID) // format validated
	applicantIDs := make([]uuid.UUID, 0, len(req.ApplicantIDs))
	for _, s := range req.ApplicantIDs {
		id, _ := uuid.Parse(s)
		applicantIDs = append(applicantIDs, id)
	}

	in := booking.CreateInput{
		DestinationCountryCode: strings.ToUpper(req.DestinationCountryCode),
		VisaTypeID:             visaTypeID,
		ProcessingSpeed:        domain.ProcessingSpeed(req.ProcessingSpeed),
		ValidityLabel:          req.ValidityLabel,
		ApplicantIDs:           applicantIDs,
	}
	if req.EntryType != nil {
		et := domain.EntryType(*req.EntryType)
		in.EntryType = &et
	}

	res, err := h.svc.Create(r.Context(), accountID, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusCreated, toCreateResponse(res))
}

// List handles GET /api/v1/bookings.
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
	out := make([]bookingResponse, 0, len(list))
	for _, b := range list {
		out = append(out, toBookingResponse(b))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"bookings": out})
}

// Get handles GET /api/v1/bookings/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	res, err := h.svc.Get(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toDetailResponse(res))
}

type updateBookingRequest struct {
	ProcessingSpeed *string  `json:"processing_speed" validate:"omitempty,oneof=normal express super_express"`
	ValidityLabel   *string  `json:"validity_label"`
	EntryType       *string  `json:"entry_type" validate:"omitempty,oneof=single multiple"`
	ApplicantIDs    []string `json:"applicant_ids" validate:"omitempty,min=1,dive,uuid"`
}

// Update handles PATCH /api/v1/bookings/{id} (draft only).
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}

	var req updateBookingRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	in := booking.UpdateInput{ValidityLabel: req.ValidityLabel, SetValidity: req.ValidityLabel != nil}
	if req.ProcessingSpeed != nil {
		ps := domain.ProcessingSpeed(*req.ProcessingSpeed)
		in.ProcessingSpeed = &ps
	}
	if req.EntryType != nil {
		et := domain.EntryType(*req.EntryType)
		in.EntryType = &et
		in.SetEntry = true
	}
	if req.ApplicantIDs != nil {
		ids := make([]uuid.UUID, 0, len(req.ApplicantIDs))
		for _, s := range req.ApplicantIDs {
			pid, _ := uuid.Parse(s)
			ids = append(ids, pid)
		}
		in.ApplicantIDs = ids
	}

	res, err := h.svc.UpdateDraft(r.Context(), accountID, id, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toDetailResponse(res))
}

// Cancel handles DELETE /api/v1/bookings/{id}.
func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	b, err := h.svc.Cancel(r.Context(), accountID, id, "")
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toBookingResponse(b))
}

// ListApplications handles GET /api/v1/bookings/{id}/applications.
func (h *Handler) ListApplications(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	apps, err := h.svc.ListApplications(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	out := make([]applicationResponse, 0, len(apps))
	for _, a := range apps {
		out = append(out, toApplicationResponse(a))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"applications": out})
}

// GetApplication handles GET /api/v1/applications/{id}.
func (h *Handler) GetApplication(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	a, err := h.svc.GetApplication(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toApplicationResponse(a))
}

// StatusHistory handles GET /api/v1/applications/{id}/status-history.
func (h *Handler) StatusHistory(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	changes, err := h.svc.StatusHistory(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	out := make([]statusChangeResponse, 0, len(changes))
	for _, c := range changes {
		out = append(out, statusChangeResponse{Status: string(c.Status), ChangedAt: c.ChangedAt.UTC().Format(time.RFC3339)})
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"history": out})
}

// scope resolves the authenticated account and the {id} path param.
func scope(w http.ResponseWriter, r *http.Request) (accountID, id uuid.UUID, ok bool) {
	accountID, ok = session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return uuid.Nil, uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid id", nil))
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, id, true
}

// --- response models ---

type bookingResponse struct {
	ID                     string  `json:"id"`
	Status                 string  `json:"status"`
	DestinationCountryCode string  `json:"destination_country_code"`
	VisaTypeID             string  `json:"visa_type_id"`
	ProcessingSpeed        string  `json:"processing_speed"`
	ValidityLabel          *string `json:"validity_label,omitempty"`
	EntryType              *string `json:"entry_type,omitempty"`
	TotalAmountPaise       int64   `json:"total_amount_paise"`
	Currency               string  `json:"currency"`
	CancelledAt            *string `json:"cancelled_at,omitempty"`
	CancellationReason     *string `json:"cancellation_reason,omitempty"`
	CreatedAt              string  `json:"created_at"`
	UpdatedAt              string  `json:"updated_at"`
}

type applicationResponse struct {
	ID                     string `json:"id"`
	BookingID              string `json:"booking_id"`
	ApplicantID            string `json:"applicant_id"`
	UserFacingStatus       string `json:"user_facing_status"`
	DestinationCountryCode string `json:"destination_country_code"`
	VisaTypeID             string `json:"visa_type_id"`
	ProcessingSpeed        string `json:"processing_speed"`
	ServiceFeePaise        int64  `json:"service_fee_paise"`
	EmbassyFeePaise        int64  `json:"embassy_fee_paise"`
	CreatedAt              string `json:"created_at"`
	UpdatedAt              string `json:"updated_at"`
}

type statusChangeResponse struct {
	Status    string `json:"status"`
	ChangedAt string `json:"changed_at"`
}

type bookingDetailResponse struct {
	bookingResponse
	Applications []applicationResponse `json:"applications"`
}

type createApplicationResponse struct {
	ApplicationID string `json:"application_id"`
	ApplicantID   string `json:"applicant_id"`
}

type createBookingResponse struct {
	BookingID           string                      `json:"booking_id"`
	Status              string                      `json:"status"`
	EstimatedTotalPaise int64                       `json:"estimated_total_paise"`
	Applications        []createApplicationResponse `json:"applications"`
}

func toBookingResponse(b *domain.Booking) bookingResponse {
	resp := bookingResponse{
		ID:                     b.ID.String(),
		Status:                 string(b.Status),
		DestinationCountryCode: b.DestinationCountryCode,
		VisaTypeID:             b.VisaTypeID.String(),
		ProcessingSpeed:        string(b.ProcessingSpeed),
		ValidityLabel:          b.ValidityLabel,
		TotalAmountPaise:       b.TotalAmountPaise,
		Currency:               b.Currency,
		CancellationReason:     b.CancellationReason,
		CreatedAt:              b.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:              b.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if b.EntryType != nil {
		s := string(*b.EntryType)
		resp.EntryType = &s
	}
	if b.CancelledAt != nil {
		s := b.CancelledAt.UTC().Format(time.RFC3339)
		resp.CancelledAt = &s
	}
	return resp
}

func toApplicationResponse(a *domain.Application) applicationResponse {
	return applicationResponse{
		ID:                     a.ID.String(),
		BookingID:              a.BookingID.String(),
		ApplicantID:            a.ApplicantID.String(),
		UserFacingStatus:       string(a.UserFacingStatus),
		DestinationCountryCode: a.DestinationCountryCode,
		VisaTypeID:             a.VisaTypeID.String(),
		ProcessingSpeed:        string(a.ProcessingSpeed),
		ServiceFeePaise:        a.ServiceFeePaise,
		EmbassyFeePaise:        a.EmbassyFeePaise,
		CreatedAt:              a.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:              a.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func toDetailResponse(res *booking.Result) bookingDetailResponse {
	apps := make([]applicationResponse, 0, len(res.Applications))
	for _, a := range res.Applications {
		apps = append(apps, toApplicationResponse(a))
	}
	return bookingDetailResponse{bookingResponse: toBookingResponse(res.Booking), Applications: apps}
}

func toCreateResponse(res *booking.Result) createBookingResponse {
	apps := make([]createApplicationResponse, 0, len(res.Applications))
	for _, a := range res.Applications {
		apps = append(apps, createApplicationResponse{ApplicationID: a.ID.String(), ApplicantID: a.ApplicantID.String()})
	}
	return createBookingResponse{
		BookingID:           res.Booking.ID.String(),
		Status:              string(res.Booking.Status),
		EstimatedTotalPaise: res.Booking.TotalAmountPaise,
		Applications:        apps,
	}
}
