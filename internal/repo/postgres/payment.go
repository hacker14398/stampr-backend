package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/repo"
	"github.com/itachi47/stampr-backend/internal/state"
)

// PaymentRepo is a Postgres-backed repo.PaymentRepo. Capture and failure are
// multi-row transactions: the payment, its booking, and that booking's
// applications move together (spec §4.6).
type PaymentRepo struct {
	pool *pgxpool.Pool
}

var _ repo.PaymentRepo = (*PaymentRepo)(nil)

// NewPaymentRepo returns a Postgres-backed payment repository.
func NewPaymentRepo(pool *pgxpool.Pool) *PaymentRepo {
	return &PaymentRepo{pool: pool}
}

const paymentColumns = `
	id::text, booking_id::text, razorpay_order_id, razorpay_payment_id, razorpay_signature,
	amount_paise, currency, status, payment_method, captured_at, failure_reason,
	idempotency_key, created_at, updated_at`

// CreateOrder inserts the payment and, in the same transaction, locks the
// booking (draft → awaiting_payment) and its applications (draft →
// payment_pending). The booking must be a draft; otherwise ErrConflict. The
// partial unique index guards against a second active payment per booking.
func (r *PaymentRepo) CreateOrder(ctx context.Context, p *domain.Payment) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Lock the booking and confirm it is payable.
	var status string
	err = tx.QueryRow(ctx,
		`SELECT status FROM bookings WHERE id = $1::uuid FOR UPDATE`,
		p.BookingID.String(),
	).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return repo.ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != string(domain.BookingStatusDraft) {
		return repo.ErrConflict
	}

	const insertQ = `
		INSERT INTO payments (
			booking_id, razorpay_order_id, amount_paise, currency, status, idempotency_key
		) VALUES (
			$1::uuid, $2, $3, $4, $5::payment_status, $6
		)
		RETURNING id::text, created_at, updated_at`
	var idStr string
	if err := tx.QueryRow(ctx, insertQ,
		p.BookingID.String(), p.RazorpayOrderID, p.AmountPaise, p.Currency,
		string(p.Status), p.IdempotencyKey,
	).Scan(&idStr, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return mapWriteErr(err)
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse payment id: %w", err)
	}
	p.ID = id

	if _, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'awaiting_payment'::booking_status
		WHERE id = $1::uuid`,
		p.BookingID.String(),
	); err != nil {
		return err
	}

	// Documents are deferred, so applications go straight from draft to
	// payment_pending (user-facing stays draft until capture; spec §4.1, §4.2).
	if err := moveApplications(ctx, tx, p.BookingID.String(), domain.AppStatusDraft, domain.AppStatusPaymentPending); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *PaymentRepo) GetByIdempotencyKey(ctx context.Context, key string) (*domain.Payment, error) {
	q := `SELECT ` + paymentColumns + ` FROM payments WHERE idempotency_key = $1`
	return scanPayment(r.pool.QueryRow(ctx, q, key))
}

func (r *PaymentRepo) GetByOrderID(ctx context.Context, orderID string) (*domain.Payment, error) {
	q := `SELECT ` + paymentColumns + ` FROM payments WHERE razorpay_order_id = $1`
	return scanPayment(r.pool.QueryRow(ctx, q, orderID))
}

func (r *PaymentRepo) GetByBookingID(ctx context.Context, accountID, bookingID uuid.UUID) (*domain.Payment, error) {
	q := `SELECT ` + paymentColumns + `
		FROM payments p
		WHERE p.booking_id = $1::uuid
		  AND EXISTS (SELECT 1 FROM bookings b WHERE b.id = p.booking_id AND b.account_id = $2::uuid)
		ORDER BY p.created_at DESC
		LIMIT 1`
	return scanPayment(r.pool.QueryRow(ctx, q, bookingID.String(), accountID.String()))
}

func (r *PaymentRepo) MarkCaptured(ctx context.Context, orderID, paymentID, signature, method string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	bookingID, status, err := lockPaymentByOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if status == string(domain.PaymentStatusCaptured) {
		return tx.Commit(ctx) // already applied — idempotent
	}

	if _, err := tx.Exec(ctx, `
		UPDATE payments SET
			status = 'captured'::payment_status,
			razorpay_payment_id = $2, razorpay_signature = $3,
			payment_method = $4, captured_at = now()
		WHERE razorpay_order_id = $1`,
		orderID, paymentID, nullIfEmpty(signature), nullIfEmpty(method),
	); err != nil {
		return mapWriteErr(err)
	}

	// Booking → paid (only from awaiting_payment; a no-op otherwise).
	if _, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'paid'::booking_status
		WHERE id = $1::uuid AND status = 'awaiting_payment'::booking_status`,
		bookingID,
	); err != nil {
		return err
	}

	// All the booking's pending applications → payment_completed (spec §4.6).
	if err := moveApplications(ctx, tx, bookingID, domain.AppStatusPaymentPending, domain.AppStatusPaymentCompleted); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *PaymentRepo) MarkFailed(ctx context.Context, orderID, reason string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	bookingID, status, err := lockPaymentByOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if status == string(domain.PaymentStatusFailed) {
		return tx.Commit(ctx) // already applied — idempotent
	}

	if _, err := tx.Exec(ctx, `
		UPDATE payments SET status = 'failed'::payment_status, failure_reason = $2
		WHERE razorpay_order_id = $1`,
		orderID, nullIfEmpty(reason),
	); err != nil {
		return mapWriteErr(err)
	}

	// Booking rolls back to draft so the account can retry (spec §4.3).
	if _, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'draft'::booking_status
		WHERE id = $1::uuid AND status = 'awaiting_payment'::booking_status`,
		bookingID,
	); err != nil {
		return err
	}

	if err := moveApplications(ctx, tx, bookingID, domain.AppStatusPaymentPending, domain.AppStatusDraft); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *PaymentRepo) InsertWebhookEvent(ctx context.Context, e *domain.WebhookEvent) (bool, error) {
	const insertQ = `
		INSERT INTO webhook_events (source, external_event_id, event_type, payload, signature_valid)
		VALUES ($1, $2, $3, $4::jsonb, $5)
		ON CONFLICT (source, external_event_id) DO NOTHING
		RETURNING id::text`
	var idStr string
	err := r.pool.QueryRow(ctx, insertQ,
		e.Source, e.ExternalEventID, e.EventType, string(e.Payload), e.SignatureValid,
	).Scan(&idStr)
	if err == nil {
		id, perr := uuid.Parse(idStr)
		if perr != nil {
			return false, fmt.Errorf("parse webhook_event id: %w", perr)
		}
		e.ID = id
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}

	// Conflict: the event already exists — fetch its id and processed_at so the
	// caller can decide whether to (idempotently) reprocess after a prior failure.
	const selectQ = `SELECT id::text, processed_at FROM webhook_events WHERE source = $1 AND external_event_id = $2`
	if err := r.pool.QueryRow(ctx, selectQ, e.Source, e.ExternalEventID).Scan(&idStr, &e.ProcessedAt); err != nil {
		return false, err
	}
	id, perr := uuid.Parse(idStr)
	if perr != nil {
		return false, fmt.Errorf("parse webhook_event id: %w", perr)
	}
	e.ID = id
	return false, nil
}

func (r *PaymentRepo) MarkWebhookProcessed(ctx context.Context, id uuid.UUID, processingError *string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE webhook_events SET processed_at = now(), processing_error = $2
		WHERE id = $1::uuid`,
		id.String(), processingError,
	)
	return err
}

// lockPaymentByOrder selects (FOR UPDATE) a payment's booking id and status by
// order id, mapping a missing row to ErrNotFound.
func lockPaymentByOrder(ctx context.Context, tx pgx.Tx, orderID string) (bookingID, status string, err error) {
	err = tx.QueryRow(ctx,
		`SELECT booking_id::text, status FROM payments WHERE razorpay_order_id = $1 FOR UPDATE`,
		orderID,
	).Scan(&bookingID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", repo.ErrNotFound
	}
	return bookingID, status, err
}

// nullIfEmpty renders an empty string as SQL NULL, else the string.
// moveApplications moves the booking's applications in state from to state to
// (system actor), writing user_facing_status alongside and logging one
// application_state_history row per application moved.
func moveApplications(ctx context.Context, tx pgx.Tx, bookingID string, from, to domain.ApplicationInternalStatus) error {
	_, err := tx.Exec(ctx, `
		WITH moved AS (
			UPDATE applications SET
				internal_status = $3::application_internal_status,
				user_facing_status = $4::application_user_facing_status
			WHERE booking_id = $1::uuid
			  AND internal_status = $2::application_internal_status
			RETURNING id
		)
		INSERT INTO application_state_history (application_id, from_state, to_state, changed_by_system)
		SELECT id, $2::application_internal_status, $3::application_internal_status, true FROM moved`,
		bookingID, string(from), string(to), string(state.UserFacing(to)),
	)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func scanPayment(row pgx.Row) (*domain.Payment, error) {
	var (
		p      domain.Payment
		idStr  string
		bkStr  string
		status string
	)
	err := row.Scan(
		&idStr, &bkStr, &p.RazorpayOrderID, &p.RazorpayPaymentID, &p.RazorpaySignature,
		&p.AmountPaise, &p.Currency, &status, &p.PaymentMethod, &p.CapturedAt, &p.FailureReason,
		&p.IdempotencyKey, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if p.ID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse payment id: %w", err)
	}
	if p.BookingID, err = uuid.Parse(bkStr); err != nil {
		return nil, fmt.Errorf("parse booking id: %w", err)
	}
	p.Status = domain.PaymentStatus(status)
	return &p, nil
}
