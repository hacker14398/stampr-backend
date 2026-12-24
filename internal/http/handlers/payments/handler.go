// Package payments serves the payment order/verify endpoints under
// /api/v1/payments (authenticated) and the Razorpay webhook under
// /api/v1/webhooks/razorpay (unauthenticated, HMAC-verified) — spec §5.7, §7.2.
package payments

import (
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/payment"
)

// maxWebhookBytes caps the webhook body read (defensive; Razorpay bodies are
// small). Mirrors the outbound-response cap used elsewhere.
const maxWebhookBytes = 1 << 20 // 1 MiB

// Handler serves the payment routes.
type Handler struct {
	svc *payment.Service
}

// NewHandler returns the payments handler.
func NewHandler(svc *payment.Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts /payments (assumes session.RequireAuth ran upstream).
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Post("/orders", h.CreateOrder)
	r.Post("/verify", h.Verify)
	return r
}

// WebhookRoutes mounts /webhooks/razorpay (no auth; HMAC-verified in the body).
func (h *Handler) WebhookRoutes() chi.Router {
	r := chi.NewRouter()
	r.Post("/", h.Webhook)
	return r
}

type orderRequest struct {
	BookingID string `json:"booking_id" validate:"required,uuid"`
}

type orderResponse struct {
	RazorpayOrderID string `json:"razorpay_order_id"`
	RazorpayKeyID   string `json:"razorpay_key_id"`
	AmountPaise     int64  `json:"amount_paise"`
	Currency        string `json:"currency"`
	BookingID       string `json:"booking_id"`
}

// CreateOrder handles POST /api/v1/payments/orders. The Idempotency-Key header
// is required (validated in the service).
func (h *Handler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req orderRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	bookingID, _ := uuid.Parse(req.BookingID) // format validated

	res, err := h.svc.CreateOrder(r.Context(), accountID, bookingID, r.Header.Get("Idempotency-Key"))
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusCreated, orderResponse{
		RazorpayOrderID: res.RazorpayOrderID,
		RazorpayKeyID:   res.RazorpayKeyID,
		AmountPaise:     res.AmountPaise,
		Currency:        res.Currency,
		BookingID:       res.BookingID.String(),
	})
}

type verifyRequest struct {
	RazorpayOrderID   string `json:"razorpay_order_id" validate:"required"`
	RazorpayPaymentID string `json:"razorpay_payment_id" validate:"required"`
	RazorpaySignature string `json:"razorpay_signature" validate:"required"`
}

// Verify handles POST /api/v1/payments/verify (UI courtesy; the webhook is the
// source of truth for the booking's paid state).
func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	accountID, ok := session.AccountIDFromContext(r.Context())
	if !ok {
		handlers.WriteAPIError(w, r, apierr.Unauthenticated(""))
		return
	}

	var req verifyRequest
	if err := handlers.DecodeAndValidate(r, &req); err != nil {
		handlers.WriteError(w, r, err)
		return
	}

	if err := h.svc.Verify(r.Context(), accountID, req.RazorpayOrderID, req.RazorpayPaymentID, req.RazorpaySignature); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]string{"status": "verified"})
}

// Webhook handles POST /api/v1/webhooks/razorpay. The signature is verified over
// the raw body (never re-serialized JSON). It responds 200 for every
// non-retryable outcome; only a transient processing failure returns 5xx so the
// provider retries (spec §7.2).
func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBytes))
	if err != nil {
		handlers.WriteAPIError(w, r, apierr.ValidationFailed("unreadable request body", nil))
		return
	}

	if err := h.svc.HandleWebhook(
		r.Context(), raw,
		r.Header.Get("X-Razorpay-Signature"),
		r.Header.Get("X-Razorpay-Event-Id"),
	); err != nil {
		// Transient failure: surface 5xx so Razorpay retries (reprocessing is
		// idempotent).
		handlers.WriteError(w, r, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
