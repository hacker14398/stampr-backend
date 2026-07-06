package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/itachi47/stampr-backend/internal/domain"
)

// PaymentRepo is the storage contract for payments and webhook events. The
// capture/fail methods coordinate the payment, its booking, and that booking's
// applications in a single transaction (spec §4.6, §6.3.3).
type PaymentRepo interface {
	// CreateOrder inserts a payment in status `created`. Populates generated
	// fields (ID, timestamps) on p. Returns ErrConflict if the idempotency key
	// is reused or the booking already has a non-failed payment.
	CreateOrder(ctx context.Context, p *domain.Payment) error
	// GetByIdempotencyKey returns the payment created under key, or ErrNotFound.
	GetByIdempotencyKey(ctx context.Context, key string) (*domain.Payment, error)
	// GetByOrderID returns the payment for a Razorpay order id, or ErrNotFound.
	GetByOrderID(ctx context.Context, orderID string) (*domain.Payment, error)
	// GetByBookingID returns the account's most recent payment for a booking, or
	// ErrNotFound.
	GetByBookingID(ctx context.Context, accountID, bookingID uuid.UUID) (*domain.Payment, error)

	// MarkCaptured records a successful capture and, in one transaction, moves
	// the booking to paid and its payment_pending applications to
	// payment_completed. Idempotent: a no-op if already captured. Returns
	// ErrNotFound if the order is unknown.
	MarkCaptured(ctx context.Context, orderID, paymentID, signature, method string) error
	// MarkFailed records a failed payment and rolls the booking back to draft
	// (and its payment_pending applications back to draft) in one transaction.
	// Idempotent. Returns ErrNotFound if the order is unknown.
	MarkFailed(ctx context.Context, orderID, reason string) error

	// InsertWebhookEvent records a received webhook, deduped on
	// (source, external_event_id). isNew is false when the event was already
	// recorded. On both paths e.ID is populated so callers can mark it processed.
	InsertWebhookEvent(ctx context.Context, e *domain.WebhookEvent) (isNew bool, err error)
	// MarkWebhookProcessed stamps processed_at (and processing_error if non-nil).
	MarkWebhookProcessed(ctx context.Context, id uuid.UUID, processingError *string) error
}
