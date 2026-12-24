package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/domain"
)

// PaymentRepo is the storage contract for payments, payment attempts and
// webhook events. Every method that changes state locks the booking row first
// (the aggregate lock), then the payment, attempt and application rows, and
// validates each status change against internal/state in the same transaction
// (spec §4.6, §6.3.3).
type PaymentRepo interface {
	// CreateOrder inserts p (status created) and moves the booking draft →
	// awaiting_payment and its applications draft → payment_pending, in one
	// transaction that locks the booking and re-checks it: owned by
	// p.AccountID (else ErrNotFound), still a draft (else ErrInvalidState), and
	// p.AmountPaise/p.Currency still equal to its total (else ErrStale). Returns
	// ErrActiveApplication if an applicant is already in checkout or active for
	// the destination + visa type elsewhere, and ErrConflict if the
	// idempotency key is taken or another order is open. Populates p.ID and
	// timestamps.
	CreateOrder(ctx context.Context, p *domain.Payment) error
	// GetByIdempotencyKey returns the account's payment created under key, or
	// ErrNotFound. Keys are scoped per account.
	GetByIdempotencyKey(ctx context.Context, accountID uuid.UUID, key string) (*domain.Payment, error)
	// GetByOrderID returns the payment for a Razorpay order id, or ErrNotFound.
	GetByOrderID(ctx context.Context, orderID string) (*domain.Payment, error)
	// GetByBookingID returns the account's most recent payment for a booking, or
	// ErrNotFound.
	GetByBookingID(ctx context.Context, accountID, bookingID uuid.UUID) (*domain.Payment, error)

	// RecordCapture records a captured payment attempt on its order. When the
	// amount and currency match the order and the booking is still payable
	// (awaiting_payment, or draft after a rollback, with an unchanged total)
	// the booking moves to paid and its applications to payment_completed;
	// any other open order on the booking is voided. Otherwise the money is
	// recorded and the attempt flagged (refund_required or amount_mismatch)
	// without touching the booking or its applications. Idempotent per
	// Razorpay payment id. Returns ErrNotFound if the order is unknown.
	RecordCapture(ctx context.Context, p domain.GatewayPayment) (domain.CaptureResult, error)
	// RecordFailure records a failed payment attempt. The order stays open
	// (created → attempted) and the booking is untouched; a captured attempt is
	// never overwritten. Returns ErrNotFound if the order is unknown.
	RecordFailure(ctx context.Context, p domain.GatewayPayment) (domain.FailureOutcome, error)

	// InsertWebhookEvent records a received webhook, deduped on
	// (source, external_event_id). isNew is false when the event was already
	// recorded. On both paths e.ID and e.ProcessedAt are populated so callers
	// can skip an already-processed event and reprocess a failed one.
	InsertWebhookEvent(ctx context.Context, e *domain.WebhookEvent) (isNew bool, err error)
	// RecordWebhookAttempt counts one processing run of the event.
	RecordWebhookAttempt(ctx context.Context, id uuid.UUID) error
	// MarkWebhookProcessed stamps processed_at and clears processing_error.
	// Call it only after processing succeeded.
	MarkWebhookProcessed(ctx context.Context, id uuid.UUID) error
	// MarkWebhookFailed records processing_error and leaves processed_at unset
	// so a redelivery is processed again.
	MarkWebhookFailed(ctx context.Context, id uuid.UUID, processingError string) error
}
