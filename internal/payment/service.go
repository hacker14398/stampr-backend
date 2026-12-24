package payment

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/state"
)

const webhookSource = "razorpay"

// Service drives a booking through the payment lifecycle: create a gateway
// order (locking the booking to awaiting_payment), verify the client handshake,
// and process provider webhooks (the source of truth for capture/failure).
type Service struct {
	payments repo.PaymentRepo
	bookings repo.BookingRepo
	gateway  Gateway
	log      *slog.Logger
}

// NewService returns a payment service.
func NewService(payments repo.PaymentRepo, bookings repo.BookingRepo, gateway Gateway, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{payments: payments, bookings: bookings, gateway: gateway, log: log}
}

// CreatedOrder is the created order handed to the client to open Checkout.
type CreatedOrder struct {
	RazorpayOrderID string
	RazorpayKeyID   string
	AmountPaise     int64
	Currency        string
	BookingID       uuid.UUID
}

// CreateOrder creates a payment order for one of the account's draft bookings,
// locking it to awaiting_payment. idempotencyKey (the client Idempotency-Key,
// scoped to the account) makes retries safe: the same key on the same booking
// replays the existing order while it is still payable; the same key on a
// different booking is a replay conflict.
func (s *Service) CreateOrder(ctx context.Context, accountID, bookingID uuid.UUID, idempotencyKey string) (*CreatedOrder, error) {
	if idempotencyKey == "" {
		return nil, apierr.ValidationFailed("Idempotency-Key header is required",
			[]apierr.FieldDetail{{Field: "Idempotency-Key", Issue: "required for payment order creation"}})
	}

	// Idempotent replay: a key this account used before returns its order.
	if existing, err := s.payments.GetByIdempotencyKey(ctx, accountID, idempotencyKey); err == nil {
		return s.replay(ctx, accountID, bookingID, existing)
	} else if !errors.Is(err, repo.ErrNotFound) {
		return nil, err
	}

	b, err := s.bookings.GetByID(ctx, accountID, bookingID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if b.Status != domain.BookingStatusDraft {
		return nil, conflictForStatus(b.Status)
	}
	if b.TotalAmountPaise <= 0 {
		return nil, apierr.Conflict("booking total must be greater than zero")
	}
	// The booking machine is the source of truth for the transition (spec §4.3).
	if err := state.Booking.Can(string(b.Status), string(domain.BookingStatusAwaitingPayment), state.ActorSystem, ""); err != nil {
		return nil, apierr.Conflict("booking cannot be moved to payment in its current state")
	}

	order, err := s.gateway.CreateOrder(ctx, OrderRequest{
		AmountPaise: b.TotalAmountPaise,
		Currency:    b.Currency,
		Receipt:     b.ID.String(),
	})
	if err != nil {
		return nil, mapGatewayErr(err)
	}

	p := &domain.Payment{
		AccountID:       accountID,
		BookingID:       b.ID,
		RazorpayOrderID: order.OrderID,
		AmountPaise:     b.TotalAmountPaise,
		Currency:        b.Currency,
		Status:          domain.PaymentStatusCreated,
		IdempotencyKey:  idempotencyKey,
	}
	// The repo locks the booking and re-checks status and total: the gateway
	// call above ran outside any lock, and a PATCH may have re-priced the
	// booking in between (review C3).
	if err := s.payments.CreateOrder(ctx, p); err != nil {
		if errors.Is(err, repo.ErrConflict) {
			// A concurrent request with the same key may have won the race:
			// answer it as a replay.
			if existing, gerr := s.payments.GetByIdempotencyKey(ctx, accountID, idempotencyKey); gerr == nil {
				return s.replay(ctx, accountID, bookingID, existing)
			}
			s.log.WarnContext(ctx, "payment order discarded: booking could not be moved to checkout",
				slog.String("booking_id", b.ID.String()), slog.String("order_id", order.OrderID), slog.Any("error", err))
		}
		switch {
		case errors.Is(err, repo.ErrStale):
			return nil, apierr.Conflict("booking changed while the order was being created; review it and pay again")
		case errors.Is(err, repo.ErrInvalidState):
			return nil, apierr.Conflict("only a draft booking can be paid")
		case errors.Is(err, repo.ErrActiveApplication):
			return nil, apierr.Conflict("an applicant is already in checkout or has an active application for this destination and visa type on another booking")
		case errors.Is(err, repo.ErrConflict):
			return nil, apierr.Conflict("a payment is already in progress for this booking")
		}
		return nil, mapNotFound(err)
	}

	return &CreatedOrder{
		RazorpayOrderID: order.OrderID,
		RazorpayKeyID:   s.gateway.KeyID(),
		AmountPaise:     p.AmountPaise,
		Currency:        p.Currency,
		BookingID:       b.ID,
	}, nil
}

// replay answers a repeated Idempotency-Key. The key is already scoped to the
// account; the order is handed out again only while it can still pay its
// booking at the booking's current total (review M7).
func (s *Service) replay(ctx context.Context, accountID, bookingID uuid.UUID, existing *domain.Payment) (*CreatedOrder, error) {
	if existing.BookingID != bookingID {
		return nil, apierr.IdempotencyKeyReplay("")
	}
	b, err := s.bookings.GetByID(ctx, accountID, existing.BookingID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if existing.Status == domain.PaymentStatusCaptured || b.Status == domain.BookingStatusPaid ||
		b.Status == domain.BookingStatusProcessing || b.Status == domain.BookingStatusClosed {
		return nil, apierr.Conflict("booking is already paid")
	}
	if !existing.Status.IsOpen() || b.Status != domain.BookingStatusAwaitingPayment ||
		b.TotalAmountPaise != existing.AmountPaise || b.Currency != existing.Currency {
		return nil, apierr.Conflict("the order for this Idempotency-Key can no longer be paid; use a new key")
	}
	return &CreatedOrder{
		RazorpayOrderID: existing.RazorpayOrderID,
		RazorpayKeyID:   s.gateway.KeyID(),
		AmountPaise:     existing.AmountPaise,
		Currency:        existing.Currency,
		BookingID:       existing.BookingID,
	}, nil
}

func conflictForStatus(st domain.BookingStatus) error {
	if st == domain.BookingStatusAwaitingPayment {
		return apierr.Conflict("a payment is already in progress for this booking; retry it in Checkout, or replay the original Idempotency-Key")
	}
	return apierr.Conflict("only a draft booking can be paid")
}

// Verify checks the Checkout handshake signature for one of the account's
// orders. It is a UI courtesy only: the webhook is the source of truth for the
// booking's paid state, so this changes no state.
func (s *Service) Verify(ctx context.Context, accountID uuid.UUID, orderID, paymentID, signature string) error {
	p, err := s.payments.GetByOrderID(ctx, orderID)
	if err != nil {
		return mapNotFound(err)
	}
	// Confirm the order belongs to the account (via its booking).
	if _, err := s.bookings.GetByID(ctx, accountID, p.BookingID); err != nil {
		return apierr.NotFound("payment not found")
	}
	if !s.gateway.VerifyPaymentSignature(orderID, paymentID, signature) {
		return apierr.ValidationFailed("payment signature verification failed",
			[]apierr.FieldDetail{{Field: "razorpay_signature", Issue: "does not match order and payment"}})
	}
	return nil
}

// webhookEnvelope is the subset of a Razorpay webhook body we consume (spec §7.2).
type webhookEnvelope struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity struct {
				ID               string `json:"id"`
				OrderID          string `json:"order_id"`
				Amount           int64  `json:"amount"`
				Currency         string `json:"currency"`
				Method           string `json:"method"`
				ErrorCode        string `json:"error_code"`
				ErrorDescription string `json:"error_description"`
			} `json:"entity"`
		} `json:"payment"`
	} `json:"payload"`
}

// permanentError marks a processing failure a redelivery cannot fix (a
// malformed payload). It is recorded on the event but acknowledged, so the
// provider does not retry it for a day and disable the endpoint.
type permanentError struct{ msg string }

func (e *permanentError) Error() string { return e.msg }

// HandleWebhook verifies and processes a provider webhook. It returns nil on
// every non-retryable outcome (so the handler responds 200): an invalid
// signature is logged and dropped, an already-processed event is ignored, and
// a permanent processing error is recorded on the event. A non-nil error is a
// transient failure: the event stays unprocessed (processed_at unset,
// processing_error recorded) and the provider's redelivery processes it again
// (review C2). Processing is idempotent per Razorpay payment id, so
// reprocessing is safe.
func (s *Service) HandleWebhook(ctx context.Context, rawBody []byte, signature, eventID string) error {
	if !s.gateway.VerifyWebhookSignature(rawBody, signature) {
		// Never process an unverified event; acknowledge with 200 anyway so the
		// provider does not retry a forged/misconfigured call (spec §7.2).
		s.log.WarnContext(ctx, "razorpay webhook: invalid signature — dropped")
		return nil
	}

	var evt webhookEnvelope
	if err := json.Unmarshal(rawBody, &evt); err != nil {
		s.log.WarnContext(ctx, "razorpay webhook: unparseable body — dropped", slog.Any("error", err))
		return nil
	}

	if eventID == "" {
		// Fall back to a deterministic id so retries still dedup.
		eventID = evt.Event + ":" + evt.Payload.Payment.Entity.ID
	}

	we := &domain.WebhookEvent{
		Source:          webhookSource,
		ExternalEventID: eventID,
		EventType:       evt.Event,
		Payload:         rawBody,
		SignatureValid:  true,
	}
	if _, err := s.payments.InsertWebhookEvent(ctx, we); err != nil {
		return err
	}
	if we.ProcessedAt != nil {
		s.log.InfoContext(ctx, "razorpay webhook: duplicate event ignored",
			slog.String("event_id", eventID), slog.String("event", evt.Event))
		return nil
	}
	if err := s.payments.RecordWebhookAttempt(ctx, we.ID); err != nil {
		return err
	}

	procErr := s.dispatch(ctx, evt)
	if procErr == nil {
		return s.payments.MarkWebhookProcessed(ctx, we.ID)
	}

	s.log.ErrorContext(ctx, "razorpay webhook: processing failed",
		slog.String("event_id", eventID), slog.String("event", evt.Event),
		slog.Int("attempt", we.ProcessingAttempts+1), slog.Any("error", procErr))
	if err := s.payments.MarkWebhookFailed(ctx, we.ID, procErr.Error()); err != nil {
		return errors.Join(procErr, err)
	}
	var perm *permanentError
	if errors.As(procErr, &perm) {
		return nil
	}
	return procErr
}

// dispatch applies a verified event. Unknown orders and unhandled event types
// are logged and treated as success (no retry).
func (s *Service) dispatch(ctx context.Context, evt webhookEnvelope) error {
	ent := evt.Payload.Payment.Entity
	gp := domain.GatewayPayment{
		OrderID:          ent.OrderID,
		PaymentID:        ent.ID,
		AmountPaise:      ent.Amount,
		Currency:         ent.Currency,
		Method:           ent.Method,
		ErrorCode:        ent.ErrorCode,
		ErrorDescription: ent.ErrorDescription,
	}
	switch evt.Event {
	case "payment.captured":
		if gp.OrderID == "" || gp.PaymentID == "" {
			return &permanentError{"payment.captured: missing order_id or payment id"}
		}
		res, err := s.payments.RecordCapture(ctx, gp)
		if err != nil {
			return s.tolerateUnknownOrder(ctx, "payment.captured", gp.OrderID, err)
		}
		s.logCapture(ctx, gp, res)
		return nil
	case "payment.failed":
		if gp.OrderID == "" || gp.PaymentID == "" {
			return &permanentError{"payment.failed: missing order_id or payment id"}
		}
		outcome, err := s.payments.RecordFailure(ctx, gp)
		if err != nil {
			return s.tolerateUnknownOrder(ctx, "payment.failed", gp.OrderID, err)
		}
		s.log.InfoContext(ctx, "razorpay webhook: payment attempt failed",
			slog.String("order_id", gp.OrderID), slog.String("payment_id", gp.PaymentID),
			slog.String("outcome", string(outcome)), slog.String("error_code", gp.ErrorCode))
		return nil
	default:
		s.log.InfoContext(ctx, "razorpay webhook: unhandled event", slog.String("event", evt.Event))
		return nil
	}
}

// logCapture logs a recorded capture. Captured money that did not pay its
// booking needs staff action, so it is logged at error level (review M6).
func (s *Service) logCapture(ctx context.Context, gp domain.GatewayPayment, res domain.CaptureResult) {
	attrs := []any{
		slog.String("order_id", gp.OrderID), slog.String("payment_id", gp.PaymentID),
		slog.String("booking_id", res.BookingID.String()), slog.String("booking_status", string(res.BookingStatus)),
		slog.String("outcome", string(res.Outcome)),
	}
	switch res.Outcome {
	case domain.CaptureAmountMismatch:
		s.log.ErrorContext(ctx, "razorpay webhook: captured amount does not match the order — booking not marked paid",
			append(attrs,
				slog.Int64("order_amount_paise", res.OrderAmount), slog.String("order_currency", res.OrderCurrency),
				slog.Int64("captured_amount_paise", gp.AmountPaise), slog.String("captured_currency", gp.Currency))...)
	case domain.CaptureRefundRequired:
		s.log.ErrorContext(ctx, "razorpay webhook: capture could not be applied — flagged for refund",
			append(attrs, slog.String("reason", res.Reason))...)
	default:
		s.log.InfoContext(ctx, "razorpay webhook: payment captured", attrs...)
	}
}

// tolerateUnknownOrder swallows ErrNotFound (a webhook for an order we do not
// own) so the provider is not made to retry forever; other errors propagate.
func (s *Service) tolerateUnknownOrder(ctx context.Context, event, orderID string, err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		s.log.WarnContext(ctx, "razorpay webhook: unknown order — ignored",
			slog.String("event", event), slog.String("order_id", orderID))
		return nil
	}
	return err
}

func mapNotFound(err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		return apierr.NotFound("payment not found")
	}
	return err
}

func mapGatewayErr(err error) error {
	return apierr.DependencyFailure("payment provider is unavailable", err)
}
