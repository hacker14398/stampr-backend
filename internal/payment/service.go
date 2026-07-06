package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/repo"
	"github.com/itachi47/stampr-backend/internal/state"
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
// locking it to awaiting_payment. idempotencyKey (the client Idempotency-Key)
// makes retries safe: the same key on the same booking replays the existing
// order; the same key on a different booking is a replay conflict.
func (s *Service) CreateOrder(ctx context.Context, accountID, bookingID uuid.UUID, idempotencyKey string) (*CreatedOrder, error) {
	if idempotencyKey == "" {
		return nil, apierr.ValidationFailed("Idempotency-Key header is required",
			[]apierr.FieldDetail{{Field: "Idempotency-Key", Issue: "required for payment order creation"}})
	}

	// Idempotent replay: a key seen before returns its original order.
	if existing, err := s.payments.GetByIdempotencyKey(ctx, idempotencyKey); err == nil {
		if existing.BookingID != bookingID {
			return nil, apierr.IdempotencyKeyReplay("")
		}
		return &CreatedOrder{
			RazorpayOrderID: existing.RazorpayOrderID,
			RazorpayKeyID:   s.gateway.KeyID(),
			AmountPaise:     existing.AmountPaise,
			Currency:        existing.Currency,
			BookingID:       existing.BookingID,
		}, nil
	} else if !errors.Is(err, repo.ErrNotFound) {
		return nil, err
	}

	b, err := s.bookings.GetByID(ctx, accountID, bookingID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if b.Status != domain.BookingStatusDraft {
		return nil, apierr.Conflict("only a draft booking can be paid")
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
		BookingID:       b.ID,
		RazorpayOrderID: order.OrderID,
		AmountPaise:     b.TotalAmountPaise,
		Currency:        b.Currency,
		Status:          domain.PaymentStatusCreated,
		IdempotencyKey:  idempotencyKey,
	}
	if err := s.payments.CreateOrder(ctx, p); err != nil {
		if errors.Is(err, repo.ErrConflict) {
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
				Method           string `json:"method"`
				ErrorDescription string `json:"error_description"`
			} `json:"entity"`
		} `json:"payment"`
	} `json:"payload"`
}

// HandleWebhook verifies and processes a provider webhook. It returns nil on
// every non-retryable outcome (so the handler responds 200): an invalid
// signature is logged and dropped, and a duplicate already-processed event is
// ignored. A non-nil error signals a transient processing failure the provider
// should retry (the repo mutations are idempotent, so reprocessing is safe).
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
	isNew, err := s.payments.InsertWebhookEvent(ctx, we)
	if err != nil {
		return err
	}
	if !isNew && we.ProcessedAt != nil {
		s.log.InfoContext(ctx, "razorpay webhook: duplicate event ignored",
			slog.String("event_id", eventID), slog.String("event", evt.Event))
		return nil
	}

	procErr := s.dispatch(ctx, evt)

	var procErrStr *string
	if procErr != nil {
		msg := procErr.Error()
		procErrStr = &msg
		s.log.ErrorContext(ctx, "razorpay webhook: processing failed",
			slog.String("event_id", eventID), slog.String("event", evt.Event), slog.Any("error", procErr))
	}
	if err := s.payments.MarkWebhookProcessed(ctx, we.ID, procErrStr); err != nil {
		return err
	}
	return procErr
}

// dispatch applies a verified event. Unknown orders and unhandled event types
// are logged and treated as success (no retry).
func (s *Service) dispatch(ctx context.Context, evt webhookEnvelope) error {
	pay := evt.Payload.Payment.Entity
	switch evt.Event {
	case "payment.captured":
		if pay.OrderID == "" {
			return fmt.Errorf("payment.captured: missing order_id")
		}
		if err := s.payments.MarkCaptured(ctx, pay.OrderID, pay.ID, "", pay.Method); err != nil {
			return s.tolerateUnknownOrder(ctx, "payment.captured", pay.OrderID, err)
		}
		return nil
	case "payment.failed":
		if pay.OrderID == "" {
			return fmt.Errorf("payment.failed: missing order_id")
		}
		if err := s.payments.MarkFailed(ctx, pay.OrderID, pay.ErrorDescription); err != nil {
			return s.tolerateUnknownOrder(ctx, "payment.failed", pay.OrderID, err)
		}
		return nil
	default:
		s.log.InfoContext(ctx, "razorpay webhook: unhandled event", slog.String("event", evt.Event))
		return nil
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
