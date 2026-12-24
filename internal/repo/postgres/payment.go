package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/state"
)

// PaymentRepo is a Postgres-backed repo.PaymentRepo. Order creation, capture
// and failure are multi-row transactions that lock the booking first and move
// the payment, its booking and that booking's applications together through
// the state machines (spec §4.6; see transitions.go for the lock order).
type PaymentRepo struct {
	pool *pgxpool.Pool
}

var _ repo.PaymentRepo = (*PaymentRepo)(nil)

// NewPaymentRepo returns a Postgres-backed payment repository.
func NewPaymentRepo(pool *pgxpool.Pool) *PaymentRepo {
	return &PaymentRepo{pool: pool}
}

const paymentColumns = `
	id::text, account_id::text, booking_id::text, razorpay_order_id, razorpay_payment_id, razorpay_signature,
	amount_paise, currency, status, payment_method, captured_at, failure_reason,
	idempotency_key, created_at, updated_at`

func (r *PaymentRepo) CreateOrder(ctx context.Context, p *domain.Payment) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Lock the booking and re-check it: the caller priced the order from an
	// unlocked read before calling the gateway, and a PATCH may have landed in
	// between (review C3).
	b, err := lockBooking(ctx, tx, p.BookingID.String(), &p.AccountID)
	if err != nil {
		return err
	}
	if b.Status != domain.BookingStatusDraft {
		return fmt.Errorf("%w: booking is %s", repo.ErrInvalidState, b.Status)
	}
	if b.TotalAmountPaise != p.AmountPaise || b.Currency != p.Currency {
		return fmt.Errorf("%w: booking total is %d %s, order is %d %s",
			repo.ErrStale, b.TotalAmountPaise, b.Currency, p.AmountPaise, p.Currency)
	}

	apps, err := lockBookingApps(ctx, tx, b.ID.String())
	if err != nil {
		return err
	}
	// Only one booking per applicant + destination + visa type may be in
	// checkout or paid at a time (000019); refuse before money can be taken.
	busy, err := applicantsBusy(ctx, tx, applicantIDsOf(apps), b.DestinationCountryCode, b.VisaTypeID.String(),
		state.CheckoutOrActiveStatuses, b.ID.String())
	if err != nil {
		return err
	}
	if busy {
		return repo.ErrActiveApplication
	}

	const insertQ = `
		INSERT INTO payments (
			account_id, booking_id, razorpay_order_id, amount_paise, currency, status, idempotency_key
		) VALUES (
			$1::uuid, $2::uuid, $3, $4, $5, 'created'::payment_status, $6
		)
		RETURNING id::text, created_at, updated_at`
	var idStr string
	if err := tx.QueryRow(ctx, insertQ,
		b.AccountID.String(), b.ID.String(), p.RazorpayOrderID, p.AmountPaise, p.Currency, p.IdempotencyKey,
	).Scan(&idStr, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return mapWriteErr(err)
	}
	if p.ID, err = uuid.Parse(idStr); err != nil {
		return fmt.Errorf("parse payment id: %w", err)
	}
	p.AccountID = b.AccountID
	p.Status = domain.PaymentStatusCreated

	if err := transitionBooking(ctx, tx, b.ID.String(), domain.BookingStatusDraft, domain.BookingStatusAwaitingPayment, state.ActorSystem, ""); err != nil {
		return err
	}
	// Documents are deferred, so applications go straight from draft to
	// payment_pending (user-facing stays draft until capture; spec §4.1, §4.2).
	if _, err := transitionApps(ctx, tx, apps, domain.AppStatusDraft, domain.AppStatusPaymentPending, systemActor, ""); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *PaymentRepo) GetByIdempotencyKey(ctx context.Context, accountID uuid.UUID, key string) (*domain.Payment, error) {
	q := `SELECT ` + paymentColumns + ` FROM payments WHERE account_id = $1::uuid AND idempotency_key = $2`
	return scanPayment(r.pool.QueryRow(ctx, q, accountID.String(), key))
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

func (r *PaymentRepo) RecordCapture(ctx context.Context, gp domain.GatewayPayment) (domain.CaptureResult, error) {
	var res domain.CaptureResult
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)

	b, pay, att, err := lockForAttempt(ctx, tx, gp)
	if err != nil {
		return res, err
	}
	res = domain.CaptureResult{
		PaymentID: pay.id, BookingID: b.ID, BookingStatus: b.Status,
		OrderAmount: pay.amount, OrderCurrency: pay.currency,
	}
	if att != nil && att.status == domain.PaymentAttemptCaptured {
		res.Outcome = domain.CaptureDuplicate
		return res, tx.Commit(ctx)
	}

	facts := captureFacts{
		amountMatches:       gp.AmountPaise == pay.amount && strings.EqualFold(gp.Currency, pay.currency),
		paymentStatus:       pay.status,
		bookingStatus:       b.Status,
		bookingTotalMatches: b.TotalAmountPaise == pay.amount && b.Currency == pay.currency,
	}
	var apps []lockedApp
	if facts.amountMatches && b.Status == domain.BookingStatusDraft {
		// Paying a rolled-back draft moves its applications back into checkout,
		// which is only allowed if no other booking holds these applicants.
		if apps, err = lockBookingApps(ctx, tx, b.ID.String()); err != nil {
			return res, err
		}
		if facts.applicantsBusy, err = applicantsBusy(ctx, tx, applicantIDsOf(apps), b.DestinationCountryCode,
			b.VisaTypeID.String(), state.CheckoutOrActiveStatuses, b.ID.String()); err != nil {
			return res, err
		}
	}
	d := decideCapture(facts)
	if d.flag == domain.PaymentFlagAmountMismatch {
		d.reason = fmt.Sprintf("%s (order %d %s, captured %d %s)", d.reason, pay.amount, pay.currency, gp.AmountPaise, gp.Currency)
	}

	if err := upsertCapturedAttempt(ctx, tx, pay.id, att, gp, d.flag, d.reason); err != nil {
		return res, err
	}
	if d.paymentTo != "" && d.paymentTo != pay.status {
		if err := transitionPayment(ctx, tx, pay.id, pay.status, d.paymentTo, gp); err != nil {
			return res, err
		}
	}

	if d.markPaid {
		if apps == nil {
			if apps, err = lockBookingApps(ctx, tx, b.ID.String()); err != nil {
				return res, err
			}
		}
		if b.Status == domain.BookingStatusDraft {
			// Rolled back (expired) and not re-priced: take it back through
			// checkout so every step is a machine-valid transition.
			if err := transitionBooking(ctx, tx, b.ID.String(), domain.BookingStatusDraft, domain.BookingStatusAwaitingPayment, state.ActorSystem, ""); err != nil {
				return res, err
			}
			if _, err := transitionApps(ctx, tx, apps, domain.AppStatusDraft, domain.AppStatusPaymentPending, systemActor, ""); err != nil {
				return res, err
			}
		}
		if err := transitionBooking(ctx, tx, b.ID.String(), domain.BookingStatusAwaitingPayment, domain.BookingStatusPaid, state.ActorSystem, ""); err != nil {
			return res, err
		}
		// Applications not in payment_pending (e.g. cancelled) are skipped:
		// spec §4.6 "log it but proceed for the rest".
		if _, err := transitionApps(ctx, tx, apps, domain.AppStatusPaymentPending, domain.AppStatusPaymentCompleted, systemActor, ""); err != nil {
			return res, err
		}
		// Any other open order on this booking can no longer pay it; a later
		// capture on it lands on the refund-flag path.
		if err := voidOpenPayments(ctx, tx, b.ID.String(), pay.id, "superseded: booking paid by order "+gp.OrderID); err != nil {
			return res, err
		}
		res.BookingStatus = domain.BookingStatusPaid
	}

	res.Outcome = d.outcome
	res.Reason = d.reason
	return res, tx.Commit(ctx)
}

func (r *PaymentRepo) RecordFailure(ctx context.Context, gp domain.GatewayPayment) (domain.FailureOutcome, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	_, pay, att, err := lockForAttempt(ctx, tx, gp)
	if err != nil {
		return "", err
	}
	if att != nil {
		// A captured attempt is never overwritten by a late failure; a repeated
		// failure is a no-op.
		if att.status == domain.PaymentAttemptCaptured {
			return domain.FailureIgnoredCaptured, tx.Commit(ctx)
		}
		return domain.FailureDuplicate, tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO payment_attempts (
			payment_id, razorpay_payment_id, status, amount_paise, currency, payment_method,
			error_code, error_description, failed_at
		) VALUES ($1::uuid, $2, 'failed'::payment_attempt_status, $3, $4, $5, $6, $7, now())`,
		pay.id.String(), gp.PaymentID, nullIfZero(gp.AmountPaise), currencyArg(gp.Currency),
		nullIfEmpty(gp.Method), nullIfEmpty(gp.ErrorCode), nullIfEmpty(gp.ErrorDescription),
	); err != nil {
		return "", mapWriteErr(err)
	}

	// The order stays payable: Razorpay lets the customer retry on the same
	// order. Rolling the booking back is the checkout-expiry job's call (H2),
	// not a single failed attempt's.
	if pay.status == domain.PaymentStatusCreated {
		if err := transitionPayment(ctx, tx, pay.id, pay.status, domain.PaymentStatusAttempted, gp); err != nil {
			return "", err
		}
	}
	return domain.FailureRecorded, tx.Commit(ctx)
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

	// Conflict: the event already exists. Return its id and processed_at so
	// the caller skips a processed event and reprocesses a failed one.
	const selectQ = `
		SELECT id::text, processed_at, processing_error, processing_attempts
		FROM webhook_events WHERE source = $1 AND external_event_id = $2`
	if err := r.pool.QueryRow(ctx, selectQ, e.Source, e.ExternalEventID).Scan(
		&idStr, &e.ProcessedAt, &e.ProcessingError, &e.ProcessingAttempts,
	); err != nil {
		return false, err
	}
	id, perr := uuid.Parse(idStr)
	if perr != nil {
		return false, fmt.Errorf("parse webhook_event id: %w", perr)
	}
	e.ID = id
	return false, nil
}

func (r *PaymentRepo) RecordWebhookAttempt(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE webhook_events
		SET processing_attempts = processing_attempts + 1, last_attempted_at = now()
		WHERE id = $1::uuid`,
		id.String(),
	)
	return err
}

func (r *PaymentRepo) MarkWebhookProcessed(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE webhook_events SET processed_at = now(), processing_error = NULL
		WHERE id = $1::uuid`,
		id.String(),
	)
	return err
}

func (r *PaymentRepo) MarkWebhookFailed(ctx context.Context, id uuid.UUID, processingError string) error {
	// A concurrent redelivery may already have processed the event; never
	// re-open it.
	_, err := r.pool.Exec(ctx, `
		UPDATE webhook_events SET processing_error = $2
		WHERE id = $1::uuid AND processed_at IS NULL`,
		id.String(), processingError,
	)
	return err
}

// --- capture / failure internals ---

// lockedPayment is a payments row read under FOR UPDATE.
type lockedPayment struct {
	id       uuid.UUID
	status   domain.PaymentStatus
	amount   int64
	currency string
}

// lockedAttempt is a payment_attempts row read under FOR UPDATE.
type lockedAttempt struct {
	id        string
	paymentID uuid.UUID
	status    domain.PaymentAttemptStatus
}

// lockForAttempt locks, in order, the booking, the payment (order) and the
// existing attempt for gp.PaymentID (nil if none). An unknown order is
// ErrNotFound.
func lockForAttempt(ctx context.Context, tx pgx.Tx, gp domain.GatewayPayment) (*domain.Booking, *lockedPayment, *lockedAttempt, error) {
	// booking_id never changes, so reading it unlocked is safe; locking the
	// booking before the payment keeps the lock order every writer uses.
	var bookingID string
	err := tx.QueryRow(ctx, `SELECT booking_id::text FROM payments WHERE razorpay_order_id = $1`, gp.OrderID).Scan(&bookingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, repo.ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	b, err := lockBooking(ctx, tx, bookingID, nil)
	if err != nil {
		return nil, nil, nil, err
	}

	var (
		pay    lockedPayment
		idStr  string
		status string
	)
	if err := tx.QueryRow(ctx, `
		SELECT id::text, status, amount_paise, currency
		FROM payments WHERE razorpay_order_id = $1 FOR UPDATE`,
		gp.OrderID,
	).Scan(&idStr, &status, &pay.amount, &pay.currency); err != nil {
		return nil, nil, nil, err
	}
	if pay.id, err = uuid.Parse(idStr); err != nil {
		return nil, nil, nil, fmt.Errorf("parse payment id: %w", err)
	}
	pay.status = domain.PaymentStatus(status)

	var (
		att    lockedAttempt
		payStr string
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, payment_id::text, status
		FROM payment_attempts WHERE razorpay_payment_id = $1 FOR UPDATE`,
		gp.PaymentID,
	).Scan(&att.id, &payStr, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, &pay, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if att.paymentID, err = uuid.Parse(payStr); err != nil {
		return nil, nil, nil, fmt.Errorf("parse attempt payment id: %w", err)
	}
	if att.paymentID != pay.id {
		return nil, nil, nil, fmt.Errorf("razorpay payment %s is recorded against another order, not %s", gp.PaymentID, gp.OrderID)
	}
	att.status = domain.PaymentAttemptStatus(status)
	return b, &pay, &att, nil
}

// captureFacts is what the capture decision depends on, read under locks.
type captureFacts struct {
	// amountMatches: the captured amount and currency equal the order's.
	amountMatches bool
	// paymentStatus is the order's current status.
	paymentStatus domain.PaymentStatus
	// bookingStatus is the booking's current status.
	bookingStatus domain.BookingStatus
	// bookingTotalMatches: the booking's total and currency still equal the
	// order's amount (it was not re-priced after a rollback).
	bookingTotalMatches bool
	// applicantsBusy (draft bookings only): an applicant is in checkout or
	// active on another booking, so this one cannot re-enter checkout.
	applicantsBusy bool
}

// captureDecision is what to do with a captured attempt.
type captureDecision struct {
	outcome domain.CaptureOutcome
	// paymentTo is the order's new status; "" leaves it unchanged.
	paymentTo domain.PaymentStatus
	// markPaid moves the booking to paid and its applications to
	// payment_completed.
	markPaid bool
	// flag marks the attempt for staff ("" = none), with reason.
	flag   domain.PaymentAttemptFlag
	reason string
}

// decideCapture decides how a new captured attempt is applied. Captured money
// is always recorded; it pays the booking only if the amount matches the order
// and the booking is still payable at the order's price, otherwise it is
// flagged for staff (review C1, H1, M6).
func decideCapture(f captureFacts) captureDecision {
	if !f.amountMatches {
		// Never mark paid on a mismatch (M6). The order stays open, so a
		// correct capture can still pay it.
		d := captureDecision{
			outcome: domain.CaptureAmountMismatch,
			flag:    domain.PaymentFlagAmountMismatch,
			reason:  "captured amount or currency differs from the order",
		}
		if f.paymentStatus == domain.PaymentStatusCreated {
			d.paymentTo = domain.PaymentStatusAttempted
		}
		return d
	}
	switch f.paymentStatus {
	case domain.PaymentStatusCreated, domain.PaymentStatusAttempted, domain.PaymentStatusFailed:
	default:
		// The order was already captured by another payment id (or refunded):
		// this is a second payment for the same order.
		return captureDecision{
			outcome: domain.CaptureRefundRequired,
			flag:    domain.PaymentFlagRefundRequired,
			reason:  "order already captured by another payment",
		}
	}

	payable := f.bookingTotalMatches &&
		(f.bookingStatus == domain.BookingStatusAwaitingPayment ||
			(f.bookingStatus == domain.BookingStatusDraft && !f.applicantsBusy))
	if payable {
		return captureDecision{outcome: domain.CaptureApplied, paymentTo: domain.PaymentStatusCaptured, markPaid: true}
	}

	var reason string
	switch {
	case f.bookingStatus == domain.BookingStatusCancelled:
		reason = "booking cancelled"
	case f.bookingStatus != domain.BookingStatusDraft && f.bookingStatus != domain.BookingStatusAwaitingPayment:
		reason = "booking already " + string(f.bookingStatus)
	case !f.bookingTotalMatches:
		reason = "booking re-priced since the order"
	default:
		reason = "an applicant is in checkout or active on another booking"
	}
	return captureDecision{
		outcome:   domain.CaptureRefundRequired,
		paymentTo: domain.PaymentStatusCaptured,
		flag:      domain.PaymentFlagRefundRequired,
		reason:    reason,
	}
}

// upsertCapturedAttempt records gp as captured: a new attempt row, or an
// existing failed one turned captured (Razorpay late authorization).
func upsertCapturedAttempt(ctx context.Context, tx pgx.Tx, paymentID uuid.UUID, existing *lockedAttempt,
	gp domain.GatewayPayment, flag domain.PaymentAttemptFlag, reason string,
) error {
	var flagArg any
	if flag != "" {
		flagArg = string(flag)
	}
	if existing == nil {
		_, err := tx.Exec(ctx, `
			INSERT INTO payment_attempts (
				payment_id, razorpay_payment_id, status, amount_paise, currency, payment_method,
				captured_at, flag, flag_reason, flagged_at
			) VALUES (
				$1::uuid, $2, 'captured'::payment_attempt_status, $3, $4, $5,
				now(), $6::payment_attempt_flag, $7, CASE WHEN $6::payment_attempt_flag IS NULL THEN NULL ELSE now() END
			)`,
			paymentID.String(), gp.PaymentID, gp.AmountPaise, currencyArg(gp.Currency), nullIfEmpty(gp.Method),
			flagArg, nullIfEmpty(reason),
		)
		return mapWriteErr(err)
	}
	_, err := tx.Exec(ctx, `
		UPDATE payment_attempts SET
			status = 'captured'::payment_attempt_status,
			amount_paise = $2, currency = $3, payment_method = COALESCE($4, payment_method),
			captured_at = now(),
			flag = $5::payment_attempt_flag, flag_reason = $6,
			flagged_at = CASE WHEN $5::payment_attempt_flag IS NULL THEN NULL ELSE now() END
		WHERE id = $1::uuid`,
		existing.id, gp.AmountPaise, currencyArg(gp.Currency), nullIfEmpty(gp.Method), flagArg, nullIfEmpty(reason),
	)
	return err
}

// transitionPayment validates and applies an order status change. Moving to
// captured also records the capturing payment id and method.
func transitionPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID, from, to domain.PaymentStatus, gp domain.GatewayPayment) error {
	if err := state.Payment.Can(string(from), string(to), state.ActorSystem, ""); err != nil {
		return fmt.Errorf("%w: %w", repo.ErrInvalidState, err)
	}
	var err error
	if to == domain.PaymentStatusCaptured {
		_, err = tx.Exec(ctx, `
			UPDATE payments SET
				status = 'captured'::payment_status,
				razorpay_payment_id = $3, payment_method = $4, captured_at = now()
			WHERE id = $1::uuid AND status = $2::payment_status`,
			id.String(), string(from), gp.PaymentID, nullIfEmpty(gp.Method),
		)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE payments SET status = $3::payment_status
			WHERE id = $1::uuid AND status = $2::payment_status`,
			id.String(), string(from), string(to),
		)
	}
	return mapWriteErr(err)
}

// voidOpenPayments marks the booking's open orders (except keep, if set) as
// failed with reason. A later capture on a voided order is recorded and
// flagged, never applied to a booking that moved on.
func voidOpenPayments(ctx context.Context, tx pgx.Tx, bookingID string, keep uuid.UUID, reason string) error {
	rows, err := tx.Query(ctx, `
		SELECT id::text, status FROM payments
		WHERE booking_id = $1::uuid AND status IN ('created', 'attempted') AND id <> $2::uuid
		FOR UPDATE`,
		bookingID, keep.String(),
	)
	if err != nil {
		return err
	}
	type open struct {
		id     string
		status domain.PaymentStatus
	}
	var opens []open
	for rows.Next() {
		var o open
		var st string
		if err := rows.Scan(&o.id, &st); err != nil {
			rows.Close()
			return err
		}
		o.status = domain.PaymentStatus(st)
		opens = append(opens, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range opens {
		if err := state.Payment.Can(string(o.status), string(domain.PaymentStatusFailed), state.ActorSystem, ""); err != nil {
			return fmt.Errorf("%w: %w", repo.ErrInvalidState, err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE payments SET status = 'failed'::payment_status, failure_reason = $3
			WHERE id = $1::uuid AND status = $2::payment_status`,
			o.id, string(o.status), reason,
		); err != nil {
			return err
		}
	}
	return nil
}

func applicantIDsOf(apps []lockedApp) []string {
	ids := make([]string, len(apps))
	for i, a := range apps {
		ids[i] = a.applicantID
	}
	return ids
}

// currencyArg renders a gateway currency for a char(3) column: upper-cased,
// or NULL if it is not a 3-letter code.
func currencyArg(c string) any {
	if len(c) != 3 {
		return nil
	}
	return strings.ToUpper(c)
}

func nullIfZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// nullIfEmpty renders an empty string as SQL NULL, else the string.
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
		acStr  string
		bkStr  string
		status string
	)
	err := row.Scan(
		&idStr, &acStr, &bkStr, &p.RazorpayOrderID, &p.RazorpayPaymentID, &p.RazorpaySignature,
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
	if p.AccountID, err = uuid.Parse(acStr); err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	if p.BookingID, err = uuid.Parse(bkStr); err != nil {
		return nil, fmt.Errorf("parse booking id: %w", err)
	}
	p.Status = domain.PaymentStatus(status)
	return &p, nil
}
