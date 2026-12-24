//go:build integration

package payment_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/booking"
	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/payment"
	paymentfake "github.com/hacker14398/stampr-backend/internal/payment/fake"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// Distinct country code from other packages' integration fixtures: Go runs test
// packages in parallel against the same DB, so shared codes would collide.
const country = "ZZP"

// orderAmount is the total of a single-adult ZZP booking (300000 + 700000).
const orderAmount = 1000000

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func cipher() *fieldcrypt.AESCipher {
	c, err := fieldcrypt.NewAESCipher("itest-enc-secret", "itest-index-secret")
	if err != nil {
		panic(err)
	}
	return c
}

func newPricer(pool *pgxpool.Pool) *catalogue.Service {
	visaTypes := postgres.NewVisaTypeRepo(pool)
	return catalogue.NewService(postgres.NewDestinationRepo(pool), visaTypes, postgres.NewPricingRepo(pool), 15*time.Minute)
}

func newBookingServiceWith(pool *pgxpool.Pool, pricer booking.Pricer) *booking.Service {
	return booking.NewService(postgres.NewBookingRepo(pool), postgres.NewApplicantRepo(pool, cipher()), postgres.NewVisaTypeRepo(pool), pricer)
}

func newBookingService(pool *pgxpool.Pool) *booking.Service {
	return newBookingServiceWith(pool, newPricer(pool))
}

func newPaymentService(pool *pgxpool.Pool) (*payment.Service, *paymentfake.Gateway) {
	gw := paymentfake.New(nil)
	svc := payment.NewService(postgres.NewPaymentRepo(pool), postgres.NewBookingRepo(pool), gw, nil)
	return svc, gw
}

// seedCatalogue inserts a ZZP/tour visa type priced adult 300000/700000. Returns
// the visa type id and registers FK-ordered cleanup.
func seedCatalogue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	cleanupCatalogue(ctx, pool)
	t.Cleanup(func() { cleanupCatalogue(context.Background(), pool) })

	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed exec: %v\nsql: %s", err, sql)
		}
	}
	exec(`INSERT INTO destinations (country_code, display_name, is_active, popularity_rank) VALUES ($1, 'Payland', true, 998)`, country)
	exec(`INSERT INTO visa_types (country_code, code, display_name, default_processing_days) VALUES ($1, 'tour', 'Pay Tour', 10)`, country)
	exec(`INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise)
		SELECT vt.id, 'normal'::processing_speed, 'adult'::age_band, 300000, 700000
		FROM visa_types vt WHERE vt.country_code = $1 AND vt.code = 'tour'`, country)

	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM visa_types WHERE country_code=$1 AND code='tour'`, country).Scan(&id); err != nil {
		t.Fatalf("fetch visa type id: %v", err)
	}
	return uuid.MustParse(id)
}

func cleanupCatalogue(ctx context.Context, pool *pgxpool.Pool) {
	// FK order: payment_attempts -> payments -> bookings, applications ->
	// bookings/visa_types (RESTRICT).
	_, _ = pool.Exec(ctx, `DELETE FROM payment_attempts pa USING payments p, bookings b
		WHERE pa.payment_id = p.id AND p.booking_id = b.id AND b.destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM payments p USING bookings b WHERE p.booking_id = b.id AND b.destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM applications WHERE destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM bookings WHERE destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM visa_types WHERE country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM destinations WHERE country_code = $1`, country)
}

var uniq atomic.Int64

func makeAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *domain.Account {
	t.Helper()
	accounts := postgres.NewAccountRepo(pool)
	hash, err := password.Hash("supersecret123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	// Random, not clock-derived: the macOS clock ticks in microseconds, so
	// UnixNano%1e8 repeats every 100ms and collides with earlier runs.
	a := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("pay-%d-%d@example.com", time.Now().UnixNano(), uniq.Add(1)),
		Phone:        fmt.Sprintf("+9194%08d", rand.Int64N(1_0000_0000)),
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

func makeApplicant(t *testing.T, ctx context.Context, pool *pgxpool.Pool, accountID uuid.UUID) *domain.Applicant {
	t.Helper()
	repo := postgres.NewApplicantRepo(pool, cipher())
	a := &domain.Applicant{
		AccountID:   accountID,
		FirstName:   "Test",
		LastName:    "Payer",
		DateOfBirth: time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC),
		Gender:      domain.GenderOther,
		Nationality: "IND",
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatalf("create applicant: %v", err)
	}
	return a
}

// fixture is a fresh account with a single-adult draft booking.
type fixture struct {
	acc       *domain.Account
	applicant *domain.Applicant
	booking   *domain.Booking
	appID     uuid.UUID
}

func makeDraft(t *testing.T, ctx context.Context, pool *pgxpool.Pool, vtID uuid.UUID) fixture {
	t.Helper()
	acc := makeAccount(t, ctx, pool)
	ap := makeApplicant(t, ctx, pool, acc.ID)
	return bookFor(t, ctx, pool, vtID, acc, ap)
}

func bookFor(t *testing.T, ctx context.Context, pool *pgxpool.Pool, vtID uuid.UUID, acc *domain.Account, ap *domain.Applicant) fixture {
	t.Helper()
	res, err := newBookingService(pool).Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: country,
		VisaTypeID:             vtID,
		ProcessingSpeed:        domain.ProcessingSpeedNormal,
		ApplicantIDs:           []uuid.UUID{ap.ID},
	})
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	return fixture{acc: acc, applicant: ap, booking: res.Booking, appID: res.Applications[0].ID}
}

// makeDraftBooking seeds a fresh account + applicant and a single-adult draft
// booking (total 1000000 paise). Returns the account and booking.
func makeDraftBooking(t *testing.T, ctx context.Context, pool *pgxpool.Pool, vtID uuid.UUID) (*domain.Account, *domain.Booking) {
	t.Helper()
	f := makeDraft(t, ctx, pool, vtID)
	return f.acc, f.booking
}

func newKey() string { return "idem-" + uuid.NewString() }

func capturedBody(orderID, paymentID string, amount int64, currency string) []byte {
	return []byte(fmt.Sprintf(
		`{"event":"payment.captured","payload":{"payment":{"entity":{"id":%q,"order_id":%q,"amount":%d,"currency":%q,"method":"card","status":"captured"}}}}`,
		paymentID, orderID, amount, currency))
}

func capturedWebhook(orderID string) []byte {
	return capturedBody(orderID, "pay_cap_"+orderID, orderAmount, "INR")
}

func failedBody(orderID, paymentID string) []byte {
	return []byte(fmt.Sprintf(
		`{"event":"payment.failed","payload":{"payment":{"entity":{"id":%q,"order_id":%q,"amount":%d,"currency":"INR","status":"failed","error_code":"BAD_REQUEST_ERROR","error_description":"card declined"}}}}`,
		paymentID, orderID, orderAmount))
}

func failedWebhook(orderID string) []byte {
	return failedBody(orderID, "pay_fail_"+orderID)
}

func deleteWebhookEvent(ctx context.Context, pool *pgxpool.Pool, eventID string) {
	_, _ = pool.Exec(ctx, `DELETE FROM webhook_events WHERE external_event_id = $1`, eventID)
}

// deliver sends body as a fresh, correctly signed webhook event and fails the
// test on a processing error.
func deliver(t *testing.T, ctx context.Context, pool *pgxpool.Pool, svc *payment.Service, body []byte) {
	t.Helper()
	eventID := "evt-" + uuid.NewString()
	t.Cleanup(func() { deleteWebhookEvent(context.Background(), pool, eventID) })
	if err := svc.HandleWebhook(ctx, body, paymentfake.SignWebhook(body), eventID); err != nil {
		t.Fatalf("webhook: %v", err)
	}
}

func bookingStatus(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(ctx, `SELECT status FROM bookings WHERE id=$1::uuid`, id.String()).Scan(&s); err != nil {
		t.Fatalf("booking status: %v", err)
	}
	return s
}

func appStatuses(t *testing.T, ctx context.Context, pool *pgxpool.Pool, bookingID uuid.UUID) (internal, userFacing string) {
	t.Helper()
	if err := pool.QueryRow(ctx,
		`SELECT internal_status, user_facing_status FROM applications WHERE booking_id=$1::uuid LIMIT 1`,
		bookingID.String()).Scan(&internal, &userFacing); err != nil {
		t.Fatalf("app status: %v", err)
	}
	return internal, userFacing
}

func paymentStatus(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orderID string) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(ctx, `SELECT status FROM payments WHERE razorpay_order_id=$1`, orderID).Scan(&s); err != nil {
		t.Fatalf("payment status: %v", err)
	}
	return s
}

// attempt is a payment_attempts row as "status" or "status/flag".
func attempt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, paymentID string) string {
	t.Helper()
	var status string
	var flag *string
	if err := pool.QueryRow(ctx, `SELECT status, flag FROM payment_attempts WHERE razorpay_payment_id=$1`, paymentID).Scan(&status, &flag); err != nil {
		t.Fatalf("attempt %s: %v", paymentID, err)
	}
	if flag != nil {
		return status + "/" + *flag
	}
	return status
}

// history returns the application's raw state log as "from>to/actor".
func history(t *testing.T, ctx context.Context, pool *pgxpool.Pool, appID uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT coalesce(from_state::text, ''), to_state::text, changed_by_system, changed_by_account_id IS NOT NULL
		FROM application_state_history WHERE application_id = $1::uuid ORDER BY changed_at, id`, appID.String())
	if err != nil {
		t.Fatalf("query history: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var from, to string
		var system, byAccount bool
		if err := rows.Scan(&from, &to, &system, &byAccount); err != nil {
			t.Fatalf("scan: %v", err)
		}
		actor := "system"
		if byAccount {
			actor = "account"
		}
		got = append(got, fmt.Sprintf("%s>%s/%s", from, to, actor))
	}
	return got
}

func TestCreateOrderLocksBooking(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, gw := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)

	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if order.AmountPaise != orderAmount {
		t.Fatalf("amount = %d, want %d", order.AmountPaise, orderAmount)
	}
	if last, ok := gw.LastOrder(); !ok || last.OrderID != order.RazorpayOrderID {
		t.Fatalf("gateway order mismatch: %v / %s", last, order.RazorpayOrderID)
	}
	if got := bookingStatus(t, ctx, pool, bk.ID); got != string(domain.BookingStatusAwaitingPayment) {
		t.Fatalf("booking status = %s, want awaiting_payment", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, bk.ID); internal != string(domain.AppStatusPaymentPending) {
		t.Fatalf("app internal = %s, want payment_pending", internal)
	}
	if got := paymentStatus(t, ctx, pool, order.RazorpayOrderID); got != string(domain.PaymentStatusCreated) {
		t.Fatalf("payment status = %s, want created", got)
	}
}

func TestIdempotencyReplay(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	key := newKey()

	first, err := svc.CreateOrder(ctx, acc.ID, bk.ID, key)
	if err != nil {
		t.Fatalf("first order: %v", err)
	}
	// Same key + same booking → same order, no new payment row.
	replay, err := svc.CreateOrder(ctx, acc.ID, bk.ID, key)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replay.RazorpayOrderID != first.RazorpayOrderID {
		t.Fatalf("replay order = %s, want %s", replay.RazorpayOrderID, first.RazorpayOrderID)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM payments WHERE booking_id=$1::uuid`, bk.ID.String()).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("payment rows = %d, want 1", count)
	}

	// Same key + different booking of the same account → replay conflict.
	bk2 := bookFor(t, ctx, pool, vtID, acc, makeApplicant(t, ctx, pool, acc.ID)).booking
	if _, err := svc.CreateOrder(ctx, acc.ID, bk2.ID, key); !apierr.Is(err, apierr.CodeIdempotencyKeyReplay) {
		t.Fatalf("cross-booking replay = %v, want idempotency_key_replay", err)
	}
}

// TestIdempotencyKeyScopedPerAccount (M7): keys are per account, so two
// accounts can use the same key, and one account cannot replay another's order.
func TestIdempotencyKeyScopedPerAccount(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	a := makeDraft(t, ctx, pool, vtID)
	b := makeDraft(t, ctx, pool, vtID)
	key := newKey()

	orderA, err := svc.CreateOrder(ctx, a.acc.ID, a.booking.ID, key)
	if err != nil {
		t.Fatalf("A order: %v", err)
	}
	// B picks the same key for its own booking: an independent order.
	orderB, err := svc.CreateOrder(ctx, b.acc.ID, b.booking.ID, key)
	if err != nil {
		t.Fatalf("B order with the same key = %v, want success", err)
	}
	if orderB.RazorpayOrderID == orderA.RazorpayOrderID {
		t.Fatal("B was handed A's order")
	}
	// B presenting A's key and A's booking id must not see A's order.
	if res, err := svc.CreateOrder(ctx, b.acc.ID, a.booking.ID, key); !apierr.Is(err, apierr.CodeIdempotencyKeyReplay) && !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("B replaying A's key/booking = %+v, %v; want not_found or replay conflict", res, err)
	}
	c := makeDraft(t, ctx, pool, vtID)
	if res, err := svc.CreateOrder(ctx, c.acc.ID, a.booking.ID, key); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("C replaying A's key/booking = %+v, %v; want not_found", res, err)
	}
}

// TestReplayOfDeadOrderConflicts (M7): a replay returns the stored order only
// while it can still pay the booking.
func TestReplayOfDeadOrderConflicts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	// Paid: replay must not hand out the captured order again.
	paid := makeDraft(t, ctx, pool, vtID)
	key := newKey()
	order, err := svc.CreateOrder(ctx, paid.acc.ID, paid.booking.ID, key)
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	deliver(t, ctx, pool, svc, capturedWebhook(order.RazorpayOrderID))
	if res, err := svc.CreateOrder(ctx, paid.acc.ID, paid.booking.ID, key); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("replay after capture = %+v, %v; want conflict", res, err)
	}

	// Cancelled: the voided order is dead.
	cancelled := makeDraft(t, ctx, pool, vtID)
	key2 := newKey()
	if _, err := svc.CreateOrder(ctx, cancelled.acc.ID, cancelled.booking.ID, key2); err != nil {
		t.Fatalf("order: %v", err)
	}
	if _, err := bsvc.Cancel(ctx, cancelled.acc.ID, cancelled.booking.ID, ""); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if res, err := svc.CreateOrder(ctx, cancelled.acc.ID, cancelled.booking.ID, key2); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("replay after cancel = %+v, %v; want conflict", res, err)
	}
}

func TestWebhookCaptureAndDedup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	// Unique event id per run: webhook_events is not country-scoped, so a fixed
	// id would be seen as an already-processed duplicate on reruns.
	eventID := "evt-cap-" + uuid.NewString()
	t.Cleanup(func() { deleteWebhookEvent(context.Background(), pool, eventID) })

	body := capturedWebhook(order.RazorpayOrderID)
	sig := paymentfake.SignWebhook(body)
	if err := svc.HandleWebhook(ctx, body, sig, eventID); err != nil {
		t.Fatalf("webhook: %v", err)
	}

	if got := bookingStatus(t, ctx, pool, bk.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking status = %s, want paid", got)
	}
	internal, userFacing := appStatuses(t, ctx, pool, bk.ID)
	if internal != string(domain.AppStatusPaymentCompleted) || userFacing != string(domain.AppUserStatusSubmitted) {
		t.Fatalf("app status = %s/%s, want payment_completed/submitted", internal, userFacing)
	}
	if got := paymentStatus(t, ctx, pool, order.RazorpayOrderID); got != string(domain.PaymentStatusCaptured) {
		t.Fatalf("payment status = %s, want captured", got)
	}

	// Duplicate delivery of the same event id is deduped (no error, no change).
	if err := svc.HandleWebhook(ctx, body, sig, eventID); err != nil {
		t.Fatalf("duplicate webhook: %v", err)
	}
	var events, attempts int
	if err := pool.QueryRow(ctx, `SELECT count(*), max(processing_attempts) FROM webhook_events WHERE external_event_id=$1`, eventID).Scan(&events, &attempts); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 1 || attempts != 1 {
		t.Fatalf("webhook_events = %d (attempts %d), want 1 (1)", events, attempts)
	}
}

// TestFailedAttemptKeepsOrderOpen (C1): a failed attempt is recorded, but the
// order stays payable and the booking stays in checkout. Before the fix it
// rolled the booking back to draft, so a retry on the same order captured
// money against a draft booking.
func TestFailedAttemptKeepsOrderOpen(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	deliver(t, ctx, pool, svc, failedBody(order.RazorpayOrderID, "pay_f1_"+order.RazorpayOrderID))

	if got := bookingStatus(t, ctx, pool, bk.ID); got != string(domain.BookingStatusAwaitingPayment) {
		t.Fatalf("booking status = %s, want awaiting_payment", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, bk.ID); internal != string(domain.AppStatusPaymentPending) {
		t.Fatalf("app internal = %s, want payment_pending", internal)
	}
	if got := paymentStatus(t, ctx, pool, order.RazorpayOrderID); got != string(domain.PaymentStatusAttempted) {
		t.Fatalf("payment status = %s, want attempted", got)
	}
	if got := attempt(t, ctx, pool, "pay_f1_"+order.RazorpayOrderID); got != "failed" {
		t.Fatalf("attempt = %s, want failed", got)
	}
}

// TestLateFailureNeverOverwritesCapture (C1): failed-after-captured. A late
// payment.failed (for the captured payment id, or another attempt) must not
// touch a captured payment or the paid booking.
func TestLateFailureNeverOverwritesCapture(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	oid := order.RazorpayOrderID
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_A_"+oid, orderAmount, "INR"))
	deliver(t, ctx, pool, svc, failedBody(oid, "pay_A_"+oid)) // same payment id, out of order
	deliver(t, ctx, pool, svc, failedBody(oid, "pay_B_"+oid)) // another attempt, late

	if got := paymentStatus(t, ctx, pool, oid); got != string(domain.PaymentStatusCaptured) {
		t.Fatalf("payment status = %s, want captured", got)
	}
	if got := attempt(t, ctx, pool, "pay_A_"+oid); got != "captured" {
		t.Fatalf("attempt A = %s, want captured", got)
	}
	if got := attempt(t, ctx, pool, "pay_B_"+oid); got != "failed" {
		t.Fatalf("attempt B = %s, want failed", got)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking status = %s, want paid", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, f.booking.ID); internal != string(domain.AppStatusPaymentCompleted) {
		t.Fatalf("app internal = %s, want payment_completed", internal)
	}
}

// TestFailedThenCapturedOnSecondAttempt (C1): the customer's first attempt
// fails and a second attempt on the same order succeeds.
func TestFailedThenCapturedOnSecondAttempt(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	oid := order.RazorpayOrderID
	deliver(t, ctx, pool, svc, failedBody(oid, "pay_1_"+oid))
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_2_"+oid, orderAmount, "INR"))

	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking status = %s, want paid", got)
	}
	if got := paymentStatus(t, ctx, pool, oid); got != string(domain.PaymentStatusCaptured) {
		t.Fatalf("payment status = %s, want captured", got)
	}
	if a1, a2 := attempt(t, ctx, pool, "pay_1_"+oid), attempt(t, ctx, pool, "pay_2_"+oid); a1 != "failed" || a2 != "captured" {
		t.Fatalf("attempts = %s, %s; want failed, captured", a1, a2)
	}
	want := []string{">draft/account", "draft>payment_pending/system", "payment_pending>payment_completed/system"}
	if got := history(t, ctx, pool, f.appID); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("history = %v, want %v", got, want)
	}
}

// TestDuplicateCaptureAppliedOnce (C1): the same capture delivered under two
// event ids is applied once.
func TestDuplicateCaptureAppliedOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	body := capturedWebhook(order.RazorpayOrderID)
	deliver(t, ctx, pool, svc, body)
	deliver(t, ctx, pool, svc, body)

	var attempts, flagged int
	if err := pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE pa.flag IS NOT NULL)
		FROM payment_attempts pa JOIN payments p ON p.id = pa.payment_id
		WHERE p.razorpay_order_id = $1`, order.RazorpayOrderID).Scan(&attempts, &flagged); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attempts != 1 || flagged != 0 {
		t.Fatalf("attempts = %d (flagged %d), want 1 (0)", attempts, flagged)
	}
	want := []string{">draft/account", "draft>payment_pending/system", "payment_pending>payment_completed/system"}
	if got := history(t, ctx, pool, f.appID); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("history = %v, want %v", got, want)
	}
}

// TestSecondCaptureOnPaidOrderFlagsRefund (C1): a second captured payment on
// an already-captured order is recorded and flagged, never applied again.
func TestSecondCaptureOnPaidOrderFlagsRefund(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	oid := order.RazorpayOrderID
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_1_"+oid, orderAmount, "INR"))
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_2_"+oid, orderAmount, "INR"))

	if got := attempt(t, ctx, pool, "pay_2_"+oid); got != "captured/refund_required" {
		t.Fatalf("second attempt = %s, want captured/refund_required", got)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking status = %s, want paid", got)
	}
	if got := len(history(t, ctx, pool, f.appID)); got != 3 {
		t.Fatalf("history rows = %d, want 3 (no second completion)", got)
	}
}

// TestCancelVoidsOrderAndLateCaptureFlagsRefund (H1, C1, D13): cancelling an
// awaiting_payment booking cancels its applications and voids the order; a
// capture arriving afterwards is recorded and flagged for refund, and never
// moves the applications on. The applicant can then be booked and paid again.
func TestCancelVoidsOrderAndLateCaptureFlagsRefund(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	oid := order.RazorpayOrderID

	if _, err := bsvc.Cancel(ctx, f.acc.ID, f.booking.ID, "changed plans"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusCancelled) {
		t.Fatalf("booking = %s, want cancelled", got)
	}
	if internal, uf := appStatuses(t, ctx, pool, f.booking.ID); internal != string(domain.AppStatusCancelled) || uf != string(domain.AppUserStatusClosed) {
		t.Fatalf("app = %s/%s, want cancelled/closed", internal, uf)
	}
	var reason string
	if err := pool.QueryRow(ctx, `SELECT status::text || ':' || coalesce(failure_reason, '') FROM payments WHERE razorpay_order_id=$1`, oid).Scan(&reason); err != nil {
		t.Fatalf("payment: %v", err)
	}
	if reason != "failed:voided: booking cancelled" {
		t.Fatalf("payment = %q, want voided", reason)
	}

	// Late capture on the voided order.
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_late_"+oid, orderAmount, "INR"))
	if got := attempt(t, ctx, pool, "pay_late_"+oid); got != "captured/refund_required" {
		t.Fatalf("attempt = %s, want captured/refund_required", got)
	}
	if got := paymentStatus(t, ctx, pool, oid); got != string(domain.PaymentStatusCaptured) {
		t.Fatalf("payment = %s, want captured (money recorded)", got)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusCancelled) {
		t.Fatalf("booking after late capture = %s, want cancelled", got)
	}
	want := []string{">draft/account", "draft>payment_pending/system", "payment_pending>cancelled/account"}
	if got := history(t, ctx, pool, f.appID); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("history = %v, want %v", got, want)
	}

	// The cancelled booking no longer holds the applicant: rebook and pay.
	again := bookFor(t, ctx, pool, vtID, f.acc, f.applicant)
	order2, err := svc.CreateOrder(ctx, f.acc.ID, again.booking.ID, newKey())
	if err != nil {
		t.Fatalf("order on rebooking: %v", err)
	}
	deliver(t, ctx, pool, svc, capturedWebhook(order2.RazorpayOrderID))
	if got := bookingStatus(t, ctx, pool, again.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("rebooking = %s, want paid", got)
	}
}

// rollBack simulates the (future) checkout-expiry job: order failed, booking
// and applications back to draft.
func rollBack(t *testing.T, ctx context.Context, pool *pgxpool.Pool, bookingID uuid.UUID, orderID string) {
	t.Helper()
	steps := []struct {
		sql string
		arg string
	}{
		{`UPDATE payments SET status = 'failed', failure_reason = 'expired' WHERE razorpay_order_id = $1`, orderID},
		{`UPDATE bookings SET status = 'draft' WHERE id = $1::uuid`, bookingID.String()},
		{`UPDATE applications SET internal_status = 'draft', user_facing_status = 'draft' WHERE booking_id = $1::uuid`, bookingID.String()},
	}
	for _, s := range steps {
		if _, err := pool.Exec(ctx, s.sql, s.arg); err != nil {
			t.Fatalf("roll back: %v", err)
		}
	}
}

// TestCaptureOnRolledBackDraftPays (C1): a capture for an order whose booking
// was rolled back to draft (unchanged) still pays the booking.
func TestCaptureOnRolledBackDraftPays(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	rollBack(t, ctx, pool, f.booking.ID, order.RazorpayOrderID)

	deliver(t, ctx, pool, svc, capturedWebhook(order.RazorpayOrderID))
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking = %s, want paid", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, f.booking.ID); internal != string(domain.AppStatusPaymentCompleted) {
		t.Fatalf("app = %s, want payment_completed", internal)
	}
	if got := attempt(t, ctx, pool, "pay_cap_"+order.RazorpayOrderID); got != "captured" {
		t.Fatalf("attempt = %s, want captured (no flag)", got)
	}
	h := history(t, ctx, pool, f.appID)
	if got := h[len(h)-2:]; fmt.Sprint(got) != fmt.Sprint([]string{"draft>payment_pending/system", "payment_pending>payment_completed/system"}) {
		t.Fatalf("history tail = %v", got)
	}
}

// TestCaptureOnRepricedDraftFlagsRefund (C1): after a rollback the customer
// added an applicant; the old order's capture no longer covers the booking, so
// it is flagged for refund and the booking stays a draft.
func TestCaptureOnRepricedDraftFlagsRefund(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	rollBack(t, ctx, pool, f.booking.ID, order.RazorpayOrderID)
	other := makeApplicant(t, ctx, pool, f.acc.ID)
	if _, err := bsvc.UpdateDraft(ctx, f.acc.ID, f.booking.ID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{f.applicant.ID, other.ID}}); err != nil {
		t.Fatalf("patch: %v", err)
	}

	deliver(t, ctx, pool, svc, capturedWebhook(order.RazorpayOrderID))
	if got := attempt(t, ctx, pool, "pay_cap_"+order.RazorpayOrderID); got != "captured/refund_required" {
		t.Fatalf("attempt = %s, want captured/refund_required", got)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusDraft) {
		t.Fatalf("booking = %s, want draft", got)
	}
	var notDraft int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM applications WHERE booking_id=$1::uuid AND internal_status <> 'draft'`, f.booking.ID.String()).Scan(&notDraft); err != nil {
		t.Fatalf("count: %v", err)
	}
	if notDraft != 0 {
		t.Fatalf("%d applications left draft", notDraft)
	}
}

// TestCaptureAmountMismatchNotPaid (M6): a capture whose amount or currency
// differs from the order is recorded and flagged, logged at error level, and
// does not mark the booking paid; a correct capture still can.
func TestCaptureAmountMismatchNotPaid(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	var logs bytes.Buffer
	svc := payment.NewService(postgres.NewPaymentRepo(pool), postgres.NewBookingRepo(pool), paymentfake.New(nil),
		slog.New(slog.NewJSONHandler(&logs, nil)))

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	oid := order.RazorpayOrderID
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_short_"+oid, orderAmount-1, "INR"))
	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_usd_"+oid, orderAmount, "USD"))

	for _, pid := range []string{"pay_short_" + oid, "pay_usd_" + oid} {
		if got := attempt(t, ctx, pool, pid); got != "captured/amount_mismatch" {
			t.Fatalf("attempt %s = %s, want captured/amount_mismatch", pid, got)
		}
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusAwaitingPayment) {
		t.Fatalf("booking = %s, want awaiting_payment", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, f.booking.ID); internal != string(domain.AppStatusPaymentPending) {
		t.Fatalf("app = %s, want payment_pending", internal)
	}
	if !strings.Contains(logs.String(), `"level":"ERROR","msg":"razorpay webhook: captured amount does not match the order`) {
		t.Fatalf("no error-level mismatch log; logs:\n%s", logs.String())
	}

	deliver(t, ctx, pool, svc, capturedBody(oid, "pay_ok_"+oid, orderAmount, "INR"))
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking after correct capture = %s, want paid", got)
	}
}

// flakyRepo fails the first n RecordCapture calls with a transient error.
type flakyRepo struct {
	repo.PaymentRepo
	fails atomic.Int32
}

func (f *flakyRepo) RecordCapture(ctx context.Context, gp domain.GatewayPayment) (domain.CaptureResult, error) {
	if f.fails.Add(-1) >= 0 {
		return domain.CaptureResult{}, errors.New("transient: connection reset")
	}
	return f.PaymentRepo.RecordCapture(ctx, gp)
}

// TestWebhookRetriedAfterProcessingFailure (C2): a delivery whose processing
// fails stays unprocessed with the error recorded, and the provider's
// redelivery of the same event is processed. Before the fix the failed event
// was stamped processed and the redelivery dropped as a duplicate.
func TestWebhookRetriedAfterProcessingFailure(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	flaky := &flakyRepo{PaymentRepo: postgres.NewPaymentRepo(pool)}
	flaky.fails.Store(1)
	svc := payment.NewService(flaky, postgres.NewBookingRepo(pool), paymentfake.New(nil), nil)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	eventID := "evt-retry-" + uuid.NewString()
	t.Cleanup(func() { deleteWebhookEvent(context.Background(), pool, eventID) })
	body := capturedWebhook(order.RazorpayOrderID)
	sig := paymentfake.SignWebhook(body)

	type eventRow struct {
		processed bool
		errMsg    *string
		attempts  int
	}
	readEvent := func() eventRow {
		t.Helper()
		var r eventRow
		if err := pool.QueryRow(ctx, `SELECT processed_at IS NOT NULL, processing_error, processing_attempts FROM webhook_events WHERE external_event_id=$1`, eventID).
			Scan(&r.processed, &r.errMsg, &r.attempts); err != nil {
			t.Fatalf("read event: %v", err)
		}
		return r
	}

	if err := svc.HandleWebhook(ctx, body, sig, eventID); err == nil {
		t.Fatal("first delivery: want a retryable error")
	}
	if r := readEvent(); r.processed || r.errMsg == nil || r.attempts != 1 {
		t.Fatalf("after failure: processed=%v error=%v attempts=%d; want false, set, 1", r.processed, r.errMsg, r.attempts)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusAwaitingPayment) {
		t.Fatalf("booking after failure = %s, want awaiting_payment", got)
	}

	if err := svc.HandleWebhook(ctx, body, sig, eventID); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if r := readEvent(); !r.processed || r.errMsg != nil || r.attempts != 2 {
		t.Fatalf("after redelivery: processed=%v error=%v attempts=%d; want true, nil, 2", r.processed, r.errMsg, r.attempts)
	}
	if got := bookingStatus(t, ctx, pool, f.booking.ID); got != string(domain.BookingStatusPaid) {
		t.Fatalf("booking after redelivery = %s, want paid", got)
	}

	// A third delivery of the processed event is a duplicate.
	if err := svc.HandleWebhook(ctx, body, sig, eventID); err != nil {
		t.Fatalf("third delivery: %v", err)
	}
	if r := readEvent(); r.attempts != 2 {
		t.Fatalf("attempts after duplicate = %d, want 2", r.attempts)
	}
}

func TestOrderOnNonDraftBookingConflicts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	if _, err := svc.CreateOrder(ctx, acc.ID, bk.ID, newKey()); err != nil {
		t.Fatalf("first order: %v", err)
	}
	// Booking is now awaiting_payment; a new order with a fresh key must conflict.
	if _, err := svc.CreateOrder(ctx, acc.ID, bk.ID, newKey()); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("order on non-draft = %v, want conflict", err)
	}
}

// TestSecondCheckoutForSameApplicantRefused (T4): an applicant may be on two
// draft bookings, but only one of them can be in checkout at a time, so the
// same visa cannot be paid for twice.
func TestSecondCheckoutForSameApplicantRefused(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	first := makeDraft(t, ctx, pool, vtID)
	second := bookFor(t, ctx, pool, vtID, first.acc, first.applicant) // drafts do not block
	if _, err := svc.CreateOrder(ctx, first.acc.ID, first.booking.ID, newKey()); err != nil {
		t.Fatalf("first order: %v", err)
	}
	if _, err := svc.CreateOrder(ctx, first.acc.ID, second.booking.ID, newKey()); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("second checkout = %v, want conflict", err)
	}
	if got := bookingStatus(t, ctx, pool, second.booking.ID); got != string(domain.BookingStatusDraft) {
		t.Fatalf("second booking = %s, want draft", got)
	}
}

// TestStatusHistoryAcrossPayment drives order → failed attempt → successful
// attempt on the same order. The raw log has every internal move; a failed
// attempt no longer rolls the application back.
func TestStatusHistoryAcrossPayment(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	deliver(t, ctx, pool, svc, failedWebhook(order.RazorpayOrderID))
	deliver(t, ctx, pool, svc, capturedWebhook(order.RazorpayOrderID))

	want := []string{
		">draft/account",
		"draft>payment_pending/system",
		"payment_pending>payment_completed/system",
	}
	if got := history(t, ctx, pool, f.appID); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("raw history =\n%v\nwant\n%v", got, want)
	}

	timeline, err := bsvc.StatusHistory(ctx, f.acc.ID, f.appID)
	if err != nil {
		t.Fatalf("status history: %v", err)
	}
	if len(timeline) != 2 || timeline[0].Status != domain.AppUserStatusDraft || timeline[1].Status != domain.AppUserStatusSubmitted {
		t.Fatalf("timeline = %+v, want [draft submitted]", timeline)
	}

	other := makeAccount(t, ctx, pool)
	if _, err := bsvc.StatusHistory(ctx, other.ID, f.appID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner StatusHistory = %v, want not_found", err)
	}
}

// --- C3: booking edits racing order creation ---

// hookGateway runs before() inside CreateOrder, i.e. after the service read
// the booking and before the order is saved.
type hookGateway struct {
	*paymentfake.Gateway
	before func()
}

func (g *hookGateway) CreateOrder(ctx context.Context, in payment.OrderRequest) (payment.OrderResult, error) {
	if g.before != nil {
		g.before()
	}
	return g.Gateway.CreateOrder(ctx, in)
}

// hookPricer runs before() (when set) inside Quote, i.e. after UpdateDraft
// read the booking and before it writes.
type hookPricer struct {
	inner  booking.Pricer
	before atomic.Pointer[func()]
}

func (p *hookPricer) Quote(ctx context.Context, cc, code string, in catalogue.QuoteInput) (*catalogue.QuoteResult, error) {
	if fn := p.before.Load(); fn != nil {
		(*fn)()
	}
	return p.inner.Quote(ctx, cc, code, in)
}

// checkConsistent asserts the money invariants of a booking: application fees
// sum to the total; with an order, the order amount equals the total and the
// booking and every application are in checkout; without one, all are draft.
// Returns the booking's application ids.
func checkConsistent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, bookingID uuid.UUID) map[uuid.UUID]bool {
	t.Helper()
	var status string
	var total, fees int64
	var apps, pending, drafts int
	if err := pool.QueryRow(ctx, `
		SELECT b.status, b.total_amount_paise,
			coalesce(sum(a.service_fee_paise + a.embassy_fee_paise), 0), count(a.id),
			count(a.id) FILTER (WHERE a.internal_status = 'payment_pending'),
			count(a.id) FILTER (WHERE a.internal_status = 'draft')
		FROM bookings b LEFT JOIN applications a ON a.booking_id = b.id
		WHERE b.id = $1::uuid GROUP BY b.id`, bookingID.String()).Scan(&status, &total, &fees, &apps, &pending, &drafts); err != nil {
		t.Fatalf("read booking: %v", err)
	}
	if fees != total {
		t.Fatalf("application fees %d != booking total %d", fees, total)
	}
	var orders int
	var amount int64
	if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(max(amount_paise), 0) FROM payments WHERE booking_id=$1::uuid`, bookingID.String()).Scan(&orders, &amount); err != nil {
		t.Fatalf("read payments: %v", err)
	}
	switch orders {
	case 0:
		if status != "draft" || drafts != apps {
			t.Fatalf("no order but booking %s with %d/%d draft applications", status, drafts, apps)
		}
	case 1:
		if amount != total {
			t.Fatalf("UNDER-CHARGE: order %d, booking total %d", amount, total)
		}
		if status != "awaiting_payment" || pending != apps {
			t.Fatalf("order exists but booking %s with %d/%d payment_pending applications", status, pending, apps)
		}
	default:
		t.Fatalf("%d orders for one booking", orders)
	}
	ids := map[uuid.UUID]bool{}
	rows, err := pool.Query(ctx, `SELECT id::text FROM applications WHERE booking_id=$1::uuid`, bookingID.String())
	if err != nil {
		t.Fatalf("list apps: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ids[uuid.MustParse(s)] = true
	}
	return ids
}

// TestOrderRefusedWhenBookingEditedDuringCreation (C3): a PATCH lands while
// the gateway order is being created. The order must be refused, not saved at
// the old (lower) total.
func TestOrderRefusedWhenBookingEditedDuringCreation(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	bsvc := newBookingService(pool)

	f := makeDraft(t, ctx, pool, vtID)
	second := makeApplicant(t, ctx, pool, f.acc.ID)

	entered, release := make(chan struct{}), make(chan struct{})
	gw := &hookGateway{Gateway: paymentfake.New(nil), before: func() { close(entered); <-release }}
	svc := payment.NewService(postgres.NewPaymentRepo(pool), postgres.NewBookingRepo(pool), gw, nil)

	errc := make(chan error, 1)
	go func() {
		_, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
		errc <- err
	}()
	<-entered
	res, err := bsvc.UpdateDraft(ctx, f.acc.ID, f.booking.ID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{f.applicant.ID, second.ID}})
	close(release)
	orderErr := <-errc
	if err != nil {
		t.Fatalf("patch during order creation: %v", err)
	}
	if res.Booking.TotalAmountPaise != 2*orderAmount {
		t.Fatalf("patched total = %d", res.Booking.TotalAmountPaise)
	}
	if !apierr.Is(orderErr, apierr.CodeConflict) {
		t.Fatalf("order after concurrent edit = %v, want conflict", orderErr)
	}
	ids := checkConsistent(t, ctx, pool, f.booking.ID)
	if len(ids) != 2 || !ids[f.appID] {
		t.Fatalf("applications = %v, want the original plus one", ids)
	}
}

// TestEditRefusedWhenOrderCreatedDuringEdit (C3, H6): an order is created
// while a PATCH is pricing. The PATCH must not land on the booking in
// checkout: no re-pricing under the order and no wiped applications.
func TestEditRefusedWhenOrderCreatedDuringEdit(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	pricer := &hookPricer{inner: newPricer(pool)}
	bsvc := newBookingServiceWith(pool, pricer)

	f := makeDraft(t, ctx, pool, vtID)
	second := makeApplicant(t, ctx, pool, f.acc.ID)

	entered, release := make(chan struct{}), make(chan struct{})
	hook := func() { close(entered); <-release }
	pricer.before.Store(&hook)

	errc := make(chan error, 1)
	go func() {
		_, err := bsvc.UpdateDraft(ctx, f.acc.ID, f.booking.ID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{f.applicant.ID, second.ID}})
		errc <- err
	}()
	<-entered
	pricer.before.Store(nil)
	order, err := svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
	close(release)
	patchErr := <-errc
	if err != nil {
		t.Fatalf("order during edit: %v", err)
	}
	if !apierr.Is(patchErr, apierr.CodeConflict) {
		t.Fatalf("patch after order = %v, want conflict", patchErr)
	}
	ids := checkConsistent(t, ctx, pool, f.booking.ID)
	if len(ids) != 1 || !ids[f.appID] {
		t.Fatalf("applications = %v, want only the original %s", ids, f.appID)
	}
	if order.AmountPaise != orderAmount {
		t.Fatalf("order amount = %d", order.AmountPaise)
	}
}

// TestConcurrentEditAndOrderStress (C3) races PATCH (add an applicant) against
// order creation many times and checks the money invariants every time.
func TestConcurrentEditAndOrderStress(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	var orderWins, editWins int
	for i := 0; i < 25; i++ {
		f := makeDraft(t, ctx, pool, vtID)
		second := makeApplicant(t, ctx, pool, f.acc.ID)

		var wg sync.WaitGroup
		start := make(chan struct{})
		var orderErr, patchErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, orderErr = svc.CreateOrder(ctx, f.acc.ID, f.booking.ID, newKey())
		}()
		go func() {
			defer wg.Done()
			<-start
			_, patchErr = bsvc.UpdateDraft(ctx, f.acc.ID, f.booking.ID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{f.applicant.ID, second.ID}})
		}()
		close(start)
		wg.Wait()

		for _, err := range []error{orderErr, patchErr} {
			if err != nil && !apierr.Is(err, apierr.CodeConflict) {
				t.Fatalf("iteration %d: unexpected error %v", i, err)
			}
		}
		if orderErr != nil && patchErr != nil {
			t.Fatalf("iteration %d: both refused (order %v, patch %v)", i, orderErr, patchErr)
		}
		if orderErr == nil {
			orderWins++
		}
		if patchErr == nil {
			editWins++
		}
		ids := checkConsistent(t, ctx, pool, f.booking.ID)
		if !ids[f.appID] {
			t.Fatalf("iteration %d: original application %s was wiped", i, f.appID)
		}
	}
	t.Logf("order succeeded %d times, edit succeeded %d times", orderWins, editWins)
}
