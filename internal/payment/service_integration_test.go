//go:build integration

package payment_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/booking"
	"github.com/itachi47/stampr-backend/internal/catalogue"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/fieldcrypt"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/payment"
	paymentfake "github.com/itachi47/stampr-backend/internal/payment/fake"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

// Distinct country code from other packages' integration fixtures: Go runs test
// packages in parallel against the same DB, so shared codes would collide.
const country = "ZZP"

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

func newBookingService(pool *pgxpool.Pool) *booking.Service {
	visaTypes := postgres.NewVisaTypeRepo(pool)
	pricer := catalogue.NewService(postgres.NewDestinationRepo(pool), visaTypes, postgres.NewPricingRepo(pool), 15*time.Minute)
	return booking.NewService(postgres.NewBookingRepo(pool), postgres.NewApplicantRepo(pool, cipher()), visaTypes, pricer)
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
	// FK order: payments -> bookings, applications -> bookings/visa_types (RESTRICT).
	_, _ = pool.Exec(ctx, `DELETE FROM payments p USING bookings b WHERE p.booking_id = b.id AND b.destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM applications WHERE destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM bookings WHERE destination_country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM visa_types WHERE country_code = $1`, country)
	_, _ = pool.Exec(ctx, `DELETE FROM destinations WHERE country_code = $1`, country)
}

func makeAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *domain.Account {
	t.Helper()
	accounts := postgres.NewAccountRepo(pool)
	hash, err := password.Hash("supersecret123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	a := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("pay-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9198%08d", time.Now().UnixNano()%1_0000_0000),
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

// makeDraftBooking seeds a fresh account + applicant and a single-adult draft
// booking (total 1000000 paise). Returns the account and booking.
func makeDraftBooking(t *testing.T, ctx context.Context, pool *pgxpool.Pool, vtID uuid.UUID) (*domain.Account, *domain.Booking) {
	t.Helper()
	bsvc := newBookingService(pool)
	acc := makeAccount(t, ctx, pool)
	app := makeApplicant(t, ctx, pool, acc.ID)
	res, err := bsvc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: country,
		VisaTypeID:             vtID,
		ProcessingSpeed:        domain.ProcessingSpeedNormal,
		ApplicantIDs:           []uuid.UUID{app.ID},
	})
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	return acc, res.Booking
}

func capturedWebhook(orderID string) []byte {
	return []byte(fmt.Sprintf(
		`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_%s","order_id":"%s","method":"card"}}}}`,
		"cap", orderID))
}

func failedWebhook(orderID string) []byte {
	return []byte(fmt.Sprintf(
		`{"event":"payment.failed","payload":{"payment":{"entity":{"id":"pay_%s","order_id":"%s","error_description":"card declined"}}}}`,
		"fail", orderID))
}

func deleteWebhookEvent(ctx context.Context, pool *pgxpool.Pool, eventID string) {
	_, _ = pool.Exec(ctx, `DELETE FROM webhook_events WHERE external_event_id = $1`, eventID)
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

func TestCreateOrderLocksBooking(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, gw := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)

	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-1")
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if order.AmountPaise != 1000000 {
		t.Fatalf("amount = %d, want 1000000", order.AmountPaise)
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

	// A payment row exists in status created.
	var pstatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM payments WHERE razorpay_order_id=$1`, order.RazorpayOrderID).Scan(&pstatus); err != nil {
		t.Fatalf("payment row: %v", err)
	}
	if pstatus != string(domain.PaymentStatusCreated) {
		t.Fatalf("payment status = %s, want created", pstatus)
	}
}

func TestIdempotencyReplay(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)

	first, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-2")
	if err != nil {
		t.Fatalf("first order: %v", err)
	}
	// Same key + same booking → same order, no new payment row.
	replay, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-2")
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

	// Same key + different booking → replay conflict.
	_, bk2 := makeDraftBooking(t, ctx, pool, vtID)
	if _, err := svc.CreateOrder(ctx, acc.ID, bk2.ID, "idem-2"); !apierr.Is(err, apierr.CodeIdempotencyKeyReplay) {
		t.Fatalf("cross-booking replay = %v, want idempotency_key_replay", err)
	}
}

func TestWebhookCaptureAndDedup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, gw := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-3")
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
	var pstatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM payments WHERE razorpay_order_id=$1`, order.RazorpayOrderID).Scan(&pstatus); err != nil {
		t.Fatalf("payment row: %v", err)
	}
	if pstatus != string(domain.PaymentStatusCaptured) {
		t.Fatalf("payment status = %s, want captured", pstatus)
	}

	// Duplicate delivery of the same event id is deduped (no error, no change).
	if err := svc.HandleWebhook(ctx, body, sig, eventID); err != nil {
		t.Fatalf("duplicate webhook: %v", err)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_events WHERE external_event_id=$1`, eventID).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 1 {
		t.Fatalf("webhook_events = %d, want 1", events)
	}
	_ = gw
}

func TestWebhookFailureRollsBack(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-4")
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	eventID := "evt-fail-" + uuid.NewString()
	t.Cleanup(func() { deleteWebhookEvent(context.Background(), pool, eventID) })

	body := failedWebhook(order.RazorpayOrderID)
	if err := svc.HandleWebhook(ctx, body, paymentfake.SignWebhook(body), eventID); err != nil {
		t.Fatalf("webhook: %v", err)
	}

	if got := bookingStatus(t, ctx, pool, bk.ID); got != string(domain.BookingStatusDraft) {
		t.Fatalf("booking status = %s, want draft", got)
	}
	if internal, _ := appStatuses(t, ctx, pool, bk.ID); internal != string(domain.AppStatusDraft) {
		t.Fatalf("app internal = %s, want draft", internal)
	}
}

func TestOrderOnNonDraftBookingConflicts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	if _, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-5a"); err != nil {
		t.Fatalf("first order: %v", err)
	}
	// Booking is now awaiting_payment; a new order with a fresh key must conflict.
	if _, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-5b"); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("order on non-draft = %v, want conflict", err)
	}
}

// TestStatusHistoryAcrossPayment drives order → failed payment → retry →
// capture. The raw log keeps every internal move, while the user-facing
// timeline collapses the failed attempt away.
func TestStatusHistoryAcrossPayment(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newPaymentService(pool)
	bsvc := newBookingService(pool)

	acc, bk := makeDraftBooking(t, ctx, pool, vtID)
	webhook := func(body []byte) {
		t.Helper()
		eventID := "evt-hist-" + uuid.NewString()
		t.Cleanup(func() { deleteWebhookEvent(context.Background(), pool, eventID) })
		if err := svc.HandleWebhook(ctx, body, paymentfake.SignWebhook(body), eventID); err != nil {
			t.Fatalf("webhook: %v", err)
		}
	}

	order, err := svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-hist-1-"+uuid.NewString())
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	webhook(failedWebhook(order.RazorpayOrderID))
	order, err = svc.CreateOrder(ctx, acc.ID, bk.ID, "idem-hist-2-"+uuid.NewString())
	if err != nil {
		t.Fatalf("retry order: %v", err)
	}
	webhook(capturedWebhook(order.RazorpayOrderID))

	apps, err := bsvc.ListApplications(ctx, acc.ID, bk.ID)
	if err != nil || len(apps) != 1 {
		t.Fatalf("list applications: %v (%d)", err, len(apps))
	}
	appID := apps[0].ID

	rows, err := pool.Query(ctx, `
		SELECT coalesce(from_state::text, ''), to_state::text, changed_by_system, changed_by_account_id IS NOT NULL
		FROM application_state_history WHERE application_id = $1::uuid ORDER BY changed_at`, appID.String())
	if err != nil {
		t.Fatalf("query history: %v", err)
	}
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
	rows.Close()
	want := []string{
		">draft/account",
		"draft>payment_pending/system",
		"payment_pending>draft/system",
		"draft>payment_pending/system",
		"payment_pending>payment_completed/system",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("raw history =\n%v\nwant\n%v", got, want)
	}

	timeline, err := bsvc.StatusHistory(ctx, acc.ID, appID)
	if err != nil {
		t.Fatalf("status history: %v", err)
	}
	if len(timeline) != 2 || timeline[0].Status != domain.AppUserStatusDraft || timeline[1].Status != domain.AppUserStatusSubmitted {
		t.Fatalf("timeline = %+v, want [draft submitted]", timeline)
	}

	other := makeAccount(t, ctx, pool)
	if _, err := bsvc.StatusHistory(ctx, other.ID, appID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner StatusHistory = %v, want not_found", err)
	}
}
