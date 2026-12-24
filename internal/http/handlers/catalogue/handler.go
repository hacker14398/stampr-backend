// Package catalogue serves the public, no-auth catalogue endpoints under
// /api/v1/destinations (spec §5.5): browsing destinations and visa types and
// requesting a price quote. These routes are mounted outside RequireAuth.
package catalogue

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
)

// Handler serves /api/v1/destinations routes.
type Handler struct {
	svc *catalogue.Service
}

// NewHandler returns the catalogue handler.
func NewHandler(svc *catalogue.Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the catalogue endpoints on a chi router.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.List)
	r.Get("/suggest", h.Suggest)
	r.Get("/{country_code}", h.GetDestination)
	r.Get("/{country_code}/visa-types/{visa_type_code}", h.GetVisaType)
	r.Post("/{country_code}/visa-types/{visa_type_code}/quote", h.Quote)
	return r
}

// List handles GET /api/v1/destinations.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit")) // 0 or bad -> service default
	in := catalogue.ListInput{
		Search:      q.Get("search"),
		PopularOnly: q.Get("popular") == "true",
		Limit:       limit,
		Cursor:      q.Get("cursor"),
	}

	res, err := h.svc.ListDestinations(r.Context(), in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	items := make([]destinationListItemResponse, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, toListItemResponse(it))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"destinations": items,
		"next_cursor":  nullableString(res.NextCursor),
		"has_more":     res.HasMore,
	})
}

// Suggest handles GET /api/v1/destinations/suggest.
func (h *Handler) Suggest(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("q is required",
			[]apierr.FieldDetail{{Field: "q", Issue: "required"}}))
		return
	}

	list, err := h.svc.Suggest(r.Context(), query)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	out := make([]destinationResponse, 0, len(list))
	for _, d := range list {
		out = append(out, toDestinationResponse(d))
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"destinations": out})
}

// GetDestination handles GET /api/v1/destinations/{country_code}.
func (h *Handler) GetDestination(w http.ResponseWriter, r *http.Request) {
	cc, ok := countryCode(w, r)
	if !ok {
		return
	}

	detail, err := h.svc.GetDestination(r.Context(), cc)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	resp := toDestinationResponse(detail.Destination)
	visaTypes := make([]visaTypeResponse, 0, len(detail.VisaTypes))
	for _, vt := range detail.VisaTypes {
		visaTypes = append(visaTypes, toVisaTypeResponse(vt))
	}
	response.WriteJSON(w, http.StatusOK, destinationDetailResponse{
		destinationResponse: resp,
		VisaTypes:           visaTypes,
	})
}

// GetVisaType handles GET /api/v1/destinations/{country_code}/visa-types/{visa_type_code}.
func (h *Handler) GetVisaType(w http.ResponseWriter, r *http.Request) {
	cc, ok := countryCode(w, r)
	if !ok {
		return
	}
	code := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "visa_type_code")))

	detail, err := h.svc.GetVisaType(r.Context(), cc, code)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	pricing := make([]pricingResponse, 0, len(detail.Pricing))
	for _, p := range detail.Pricing {
		pricing = append(pricing, toPricingResponse(p))
	}
	response.WriteJSON(w, http.StatusOK, visaTypeDetailResponse{
		visaTypeResponse: toVisaTypeResponse(detail.VisaType),
		CountryCode:      detail.VisaType.CountryCode,
		Pricing:          pricing,
	})
}

type quoteApplicantRequest struct {
	AgeBand string `json:"age_band" validate:"required,oneof=adult minor"`
}

type quoteRequest struct {
	ProcessingSpeed string                  `json:"processing_speed" validate:"required,oneof=normal express super_express"`
	ValidityLabel   *string                 `json:"validity_label"`
	EntryType       *string                 `json:"entry_type" validate:"omitempty,oneof=single multiple"`
	Applicants      []quoteApplicantRequest `json:"applicants" validate:"required,min=1,dive"`
}

// Quote handles POST /api/v1/destinations/{country_code}/visa-types/{visa_type_code}/quote.
func (h *Handler) Quote(w http.ResponseWriter, r *http.Request) {
	cc, ok := countryCode(w, r)
	if !ok {
		return
	}
	code := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "visa_type_code")))

	var req quoteRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	in := catalogue.QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeed(req.ProcessingSpeed),
		ValidityLabel:   req.ValidityLabel,
		Applicants:      make([]catalogue.QuoteApplicant, 0, len(req.Applicants)),
	}
	if req.EntryType != nil {
		et := domain.EntryType(*req.EntryType)
		in.EntryType = &et
	}
	for _, ap := range req.Applicants {
		in.Applicants = append(in.Applicants, catalogue.QuoteApplicant{AgeBand: domain.AgeBand(ap.AgeBand)})
	}

	res, err := h.svc.Quote(r.Context(), cc, code, in)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, toQuoteResponse(res))
}

// countryCode reads and validates the {country_code} path param, upper-casing
// it. Writes a validation error and returns ok=false when it is not 3 letters.
func countryCode(w http.ResponseWriter, r *http.Request) (string, bool) {
	cc := strings.ToUpper(strings.TrimSpace(chi.URLParam(r, "country_code")))
	if len(cc) != 3 || !isAlpha(cc) {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("invalid country code",
			[]apierr.FieldDetail{{Field: "country_code", Issue: "must be a 3-letter ISO country code"}}))
		return "", false
	}
	return cc, true
}

func isAlpha(s string) bool {
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- response models ---

type destinationResponse struct {
	CountryCode    string  `json:"country_code"`
	DisplayName    string  `json:"display_name"`
	ImageURL       *string `json:"image_url,omitempty"`
	Description    *string `json:"description,omitempty"`
	PopularityRank *int    `json:"popularity_rank,omitempty"`
}

type destinationListItemResponse struct {
	destinationResponse
	VisaTypesCount     int    `json:"visa_types_count"`
	StartingPricePaise *int64 `json:"starting_price_paise,omitempty"`
}

type destinationDetailResponse struct {
	destinationResponse
	VisaTypes []visaTypeResponse `json:"visa_types"`
}

type visaTypeResponse struct {
	ID                    string  `json:"id"`
	Code                  string  `json:"code"`
	DisplayName           string  `json:"display_name"`
	Description           *string `json:"description,omitempty"`
	RequirementsMarkdown  *string `json:"requirements_markdown,omitempty"`
	DefaultProcessingDays int     `json:"default_processing_days"`
}

type visaTypeDetailResponse struct {
	visaTypeResponse
	CountryCode string            `json:"country_code"`
	Pricing     []pricingResponse `json:"pricing"`
}

type pricingResponse struct {
	ID                            string  `json:"id"`
	ProcessingSpeed               string  `json:"processing_speed"`
	ValidityLabel                 *string `json:"validity_label,omitempty"`
	EntryType                     *string `json:"entry_type,omitempty"`
	ApplicantAgeBand              string  `json:"applicant_age_band"`
	ServiceFeePaise               int64   `json:"service_fee_paise"`
	EmbassyFeePaise               int64   `json:"embassy_fee_paise"`
	MinApplicantsForGroupDiscount *int    `json:"min_applicants_for_group_discount,omitempty"`
	GroupDiscountPercent          *int    `json:"group_discount_percent,omitempty"`
}

type quoteLineItemResponse struct {
	AgeBand         string `json:"age_band"`
	ServiceFeePaise int64  `json:"service_fee_paise"`
	EmbassyFeePaise int64  `json:"embassy_fee_paise"`
	TotalPaise      int64  `json:"total_paise"`
}

type quoteResponse struct {
	CountryCode        string                  `json:"country_code"`
	VisaTypeCode       string                  `json:"visa_type_code"`
	ProcessingSpeed    string                  `json:"processing_speed"`
	ValidityLabel      *string                 `json:"validity_label,omitempty"`
	EntryType          *string                 `json:"entry_type,omitempty"`
	LineItems          []quoteLineItemResponse `json:"line_items"`
	SubtotalPaise      int64                   `json:"subtotal_paise"`
	GroupDiscountPaise int64                   `json:"group_discount_paise"`
	TotalPaise         int64                   `json:"total_paise"`
	Currency           string                  `json:"currency"`
	QuoteValidUntil    string                  `json:"quote_valid_until"`
}

func toDestinationResponse(d *domain.Destination) destinationResponse {
	return destinationResponse{
		CountryCode:    d.CountryCode,
		DisplayName:    d.DisplayName,
		ImageURL:       d.ImageURL,
		Description:    d.Description,
		PopularityRank: d.PopularityRank,
	}
}

func toListItemResponse(it *domain.DestinationListItem) destinationListItemResponse {
	return destinationListItemResponse{
		destinationResponse: toDestinationResponse(&it.Destination),
		VisaTypesCount:      it.VisaTypesCount,
		StartingPricePaise:  it.StartingPricePaise,
	}
}

func toVisaTypeResponse(vt *domain.VisaType) visaTypeResponse {
	return visaTypeResponse{
		ID:                    vt.ID.String(),
		Code:                  vt.Code,
		DisplayName:           vt.DisplayName,
		Description:           vt.Description,
		RequirementsMarkdown:  vt.RequirementsMarkdown,
		DefaultProcessingDays: vt.DefaultProcessingDays,
	}
}

func toPricingResponse(p *domain.PricingEntry) pricingResponse {
	resp := pricingResponse{
		ID:                            p.ID.String(),
		ProcessingSpeed:               string(p.ProcessingSpeed),
		ValidityLabel:                 p.ValidityLabel,
		ApplicantAgeBand:              string(p.AgeBand),
		ServiceFeePaise:               p.ServiceFeePaise,
		EmbassyFeePaise:               p.EmbassyFeePaise,
		MinApplicantsForGroupDiscount: p.MinApplicantsForGroupDiscount,
		GroupDiscountPercent:          p.GroupDiscountPercent,
	}
	if p.EntryType != nil {
		s := string(*p.EntryType)
		resp.EntryType = &s
	}
	return resp
}

func toQuoteResponse(q *catalogue.QuoteResult) quoteResponse {
	items := make([]quoteLineItemResponse, 0, len(q.LineItems))
	for _, li := range q.LineItems {
		items = append(items, quoteLineItemResponse{
			AgeBand:         string(li.AgeBand),
			ServiceFeePaise: li.ServiceFeePaise,
			EmbassyFeePaise: li.EmbassyFeePaise,
			TotalPaise:      li.TotalPaise,
		})
	}
	resp := quoteResponse{
		CountryCode:        q.CountryCode,
		VisaTypeCode:       q.VisaTypeCode,
		ProcessingSpeed:    string(q.ProcessingSpeed),
		ValidityLabel:      q.ValidityLabel,
		LineItems:          items,
		SubtotalPaise:      q.SubtotalPaise,
		GroupDiscountPaise: q.GroupDiscountPaise,
		TotalPaise:         q.TotalPaise,
		Currency:           q.Currency,
		QuoteValidUntil:    q.QuoteValidUntil.UTC().Format(time.RFC3339),
	}
	if q.EntryType != nil {
		s := string(*q.EntryType)
		resp.EntryType = &s
	}
	return resp
}
