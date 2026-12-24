//go:build integration

package booking_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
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
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/state"
)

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

func newService(pool *pgxpool.Pool) *booking.Service {
	cipher, err := fieldcrypt.NewAESCipher("itest-enc-secret", "itest-index-secret")
	if err != nil {
		panic(err)
	}
	visaTypes := postgres.NewVisaTypeRepo(pool)
	pricer := catalogue.NewService(postgres.NewDestinationRepo(pool), visaTypes, postgres.NewPricingRepo(pool), 15*time.Minute)
	return booking.NewService(postgres.NewBookingRepo(pool), postgres.NewApplicantRepo(pool, cipher), visaTypes, pricer)
}

// seedCatalogue inserts a ZZB/tour visa type priced adult 300000/700000 and
// minor 150000/400000, with a 20% group discount for parties of 2+. Returns the
// visa type id. Registers cleanup (FK-ordered).
func seedCatalogue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	cleanupCatalogue(ctx, pool)
	t.Cleanup(func() { cleanupCatalogue(context.Background(), pool) })

	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed exec: %v\nsql: %s", err, sql)
		}
	}
	exec(`INSERT INTO destinations (country_code, display_name, is_active, popularity_rank) VALUES ('ZZB', 'Testland', true, 999)`)
	exec(`INSERT INTO visa_types (country_code, code, display_name, default_processing_days) VALUES ('ZZB', 'tour', 'Test Tour', 10)`)
	exec(`INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise, min_applicants_for_group_discount, group_discount_percent)
		SELECT vt.id, 'normal'::processing_speed, p.age::age_band, p.s, p.e, 2, 20
		FROM visa_types vt
		CROSS JOIN (VALUES ('adult', 300000, 700000), ('minor', 150000, 400000)) AS p(age, s, e)
		WHERE vt.country_code = 'ZZB' AND vt.code = 'tour'`)

	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM visa_types WHERE country_code='ZZB' AND code='tour'`).Scan(&id); err != nil {
		t.Fatalf("fetch visa type id: %v", err)
	}
	return uuid.MustParse(id)
}

func cleanupCatalogue(ctx context.Context, pool *pgxpool.Pool) {
	// FK order: applications and bookings reference visa_types (RESTRICT).
	_, _ = pool.Exec(ctx, `DELETE FROM applications WHERE destination_country_code = 'ZZB'`)
	_, _ = pool.Exec(ctx, `DELETE FROM bookings WHERE destination_country_code = 'ZZB'`)
	_, _ = pool.Exec(ctx, `DELETE FROM visa_types WHERE country_code = 'ZZB'`)
	_, _ = pool.Exec(ctx, `DELETE FROM destinations WHERE country_code = 'ZZB'`)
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
		Email:        fmt.Sprintf("bk-%d-%d@example.com", time.Now().UnixNano(), rand.Int64()),
		Phone:        fmt.Sprintf("+9195%08d", rand.Int64N(1_0000_0000)), // random: clock-derived numbers collide across runs
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

func makeApplicant(t *testing.T, ctx context.Context, pool *pgxpool.Pool, accountID uuid.UUID, dob time.Time) *domain.Applicant {
	t.Helper()
	cipher, _ := fieldcrypt.NewAESCipher("itest-enc-secret", "itest-index-secret")
	repo := postgres.NewApplicantRepo(pool, cipher)
	a := &domain.Applicant{
		AccountID:   accountID,
		FirstName:   "Test",
		LastName:    "Applicant",
		DateOfBirth: dob,
		Gender:      domain.GenderOther,
		Nationality: "IND",
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatalf("create applicant: %v", err)
	}
	return a
}

var (
	adultDOB = time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC)
	minorDOB = time.Date(2015, 5, 10, 0, 0, 0, 0, time.UTC)
)

func TestCreateLocksPricing(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	adult := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	minor := makeApplicant(t, ctx, pool, acc.ID, minorDOB)

	res, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB",
		VisaTypeID:             vtID,
		ProcessingSpeed:        domain.ProcessingSpeedNormal,
		ApplicantIDs:           []uuid.UUID{adult.ID, minor.ID},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if res.Booking.Status != domain.BookingStatusDraft {
		t.Fatalf("status = %s, want draft", res.Booking.Status)
	}
	// subtotal (300000+700000)+(150000+400000)=1550000; discount 20% of service
	// fees (300000+150000)=90000; total 1460000.
	if res.Booking.TotalAmountPaise != 1460000 {
		t.Fatalf("total = %d, want 1460000", res.Booking.TotalAmountPaise)
	}
	if len(res.Applications) != 2 {
		t.Fatalf("applications = %d, want 2", len(res.Applications))
	}
	fees := map[uuid.UUID][2]int64{}
	for _, a := range res.Applications {
		fees[a.ApplicantID] = [2]int64{a.ServiceFeePaise, a.EmbassyFeePaise}
		if a.InternalStatus != domain.AppStatusDraft || a.UserFacingStatus != domain.AppUserStatusDraft {
			t.Fatalf("app status = %s/%s", a.InternalStatus, a.UserFacingStatus)
		}
	}
	// Each application stores its net fees: the 90000 discount is split in
	// proportion to the service fees (60000 + 30000), so the fees sum to the
	// total and a per-application refund cannot exceed what was paid (H7).
	if fees[adult.ID] != [2]int64{240000, 700000} {
		t.Fatalf("adult fees = %v, want [240000 700000]", fees[adult.ID])
	}
	if fees[minor.ID] != [2]int64{120000, 400000} {
		t.Fatalf("minor fees = %v, want [120000 400000]", fees[minor.ID])
	}

	// Get returns the booking with its applications nested.
	got, err := svc.Get(ctx, acc.ID, res.Booking.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Applications) != 2 {
		t.Fatalf("get applications = %d", len(got.Applications))
	}

	// Cancel from draft, then patch is rejected.
	if _, err := svc.Cancel(ctx, acc.ID, res.Booking.ID, ""); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.UpdateDraft(ctx, acc.ID, res.Booking.ID, booking.UpdateInput{}); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("patch after cancel = %v, want conflict", err)
	}
}

func TestTransactionAtomicity(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	b := makeApplicant(t, ctx, pool, acc.ID, adultDOB)

	// b already has an active (paid) application.
	first, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: []uuid.UUID{b.ID},
	})
	if err != nil {
		t.Fatalf("first booking: %v", err)
	}
	setAppStatus(t, ctx, pool, first.Applications[0].ID, domain.AppStatusPaymentCompleted)

	// Creating a booking for [a, b] must fail on b's duplicate active
	// application and roll the whole booking back — a gets no application.
	if _, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: []uuid.UUID{a.ID, b.ID},
	}); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("second booking = %v, want conflict", err)
	}

	var appsForA, bookingsForAcc int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM applications WHERE applicant_id=$1::uuid`, a.ID.String()).Scan(&appsForA); err != nil {
		t.Fatalf("count apps: %v", err)
	}
	if appsForA != 0 {
		t.Fatalf("applicant A has %d applications, want 0 (rollback)", appsForA)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM bookings WHERE account_id=$1::uuid`, acc.ID.String()).Scan(&bookingsForAcc); err != nil {
		t.Fatalf("count bookings: %v", err)
	}
	if bookingsForAcc != 1 {
		t.Fatalf("account has %d bookings, want 1 (no orphan)", bookingsForAcc)
	}
}

func TestOwnershipScoping(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	owner := makeAccount(t, ctx, pool)
	other := makeAccount(t, ctx, pool)
	applicant := makeApplicant(t, ctx, pool, owner.ID, adultDOB)

	res, err := svc.Create(ctx, owner.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: []uuid.UUID{applicant.ID},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := svc.Get(ctx, other.ID, res.Booking.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner Get = %v, want not_found", err)
	}
	if _, err := svc.GetApplication(ctx, other.ID, res.Applications[0].ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner GetApplication = %v, want not_found", err)
	}
}

// TestPreviewSurvivesCatalogueDeactivation checks the preview read model is
// account-scoped and still renders after the destination is deactivated.
func TestPreviewSurvivesCatalogueDeactivation(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	ap := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	res, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB",
		VisaTypeID:             vtID,
		ProcessingSpeed:        domain.ProcessingSpeedNormal,
		ApplicantIDs:           []uuid.UUID{ap.ID},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	app := res.Applications[0]

	if _, err := pool.Exec(ctx, `UPDATE destinations SET is_active = false WHERE country_code = 'ZZB'`); err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	p, err := svc.Preview(ctx, acc.ID, app.ID)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if p.ApplicationID != app.ID || p.FirstName != "Test" || p.LastName != "Applicant" ||
		p.ServiceFeePaise != app.ServiceFeePaise || p.EmbassyFeePaise != app.EmbassyFeePaise ||
		p.DestinationName == "" || p.VisaTypeName == "" || p.UserFacingStatus != "draft" {
		t.Fatalf("preview = %+v", p)
	}

	other := makeAccount(t, ctx, pool)
	if _, err := svc.Preview(ctx, other.ID, app.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner Preview = %v, want not_found", err)
	}
}

// setAppStatus forces an application's status (test setup for states the
// admin program will reach).
func setAppStatus(t *testing.T, ctx context.Context, pool *pgxpool.Pool, appID uuid.UUID, st domain.ApplicationInternalStatus) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		UPDATE applications SET internal_status = $2::application_internal_status,
			user_facing_status = $3::application_user_facing_status
		WHERE id = $1::uuid`, appID.String(), string(st), string(state.UserFacing(st))); err != nil {
		t.Fatalf("set app status %s: %v", st, err)
	}
}

func create(t *testing.T, ctx context.Context, svc *booking.Service, acc *domain.Account, vtID uuid.UUID, ids ...uuid.UUID) *booking.Result {
	t.Helper()
	res, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: ids,
	})
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	return res
}

func sumFees(apps []*domain.Application) int64 {
	var n int64
	for _, a := range apps {
		n += a.ServiceFeePaise + a.EmbassyFeePaise
	}
	return n
}

// TestGroupDiscountAllocatedToApplications (H7): with a discount that does not
// divide evenly, the per-application net fees still sum exactly to the total,
// no application is discounted beyond its service fee, and re-pricing the same
// booking gives the same split.
func TestGroupDiscountAllocatedToApplications(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	exec := func(sql string) {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO visa_types (country_code, code, display_name, default_processing_days) VALUES ('ZZB', 'odd', 'Odd Tour', 10)`)
	exec(`INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise, min_applicants_for_group_discount, group_discount_percent)
		SELECT vt.id, 'normal'::processing_speed, p.age::age_band, p.s, p.e, 3, 7
		FROM visa_types vt
		CROSS JOIN (VALUES ('adult', 333333, 700001), ('minor', 100001, 400000)) AS p(age, s, e)
		WHERE vt.country_code = 'ZZB' AND vt.code = 'odd'`)
	var vtStr string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM visa_types WHERE country_code='ZZB' AND code='odd'`).Scan(&vtStr); err != nil {
		t.Fatalf("visa type: %v", err)
	}
	vtID := uuid.MustParse(vtStr)

	acc := makeAccount(t, ctx, pool)
	a1 := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	a2 := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	m := makeApplicant(t, ctx, pool, acc.ID, minorDOB)
	res := create(t, ctx, svc, acc, vtID, a1.ID, a2.ID, m.ID)

	// Service fees 766667, discount floor(7%) = 53666, subtotal 2566669.
	const wantTotal = 333333 + 700001 + 333333 + 700001 + 100001 + 400000 - 53666
	if res.Booking.TotalAmountPaise != wantTotal {
		t.Fatalf("total = %d, want %d", res.Booking.TotalAmountPaise, wantTotal)
	}
	if got := sumFees(res.Applications); got != res.Booking.TotalAmountPaise {
		t.Fatalf("application fees sum to %d, booking total %d", got, res.Booking.TotalAmountPaise)
	}
	gross := map[uuid.UUID]int64{a1.ID: 333333, a2.ID: 333333, m.ID: 100001}
	split := map[uuid.UUID]int64{}
	for _, a := range res.Applications {
		disc := gross[a.ApplicantID] - a.ServiceFeePaise
		if disc < 0 || disc > gross[a.ApplicantID] {
			t.Fatalf("applicant %s discount %d out of range", a.ApplicantID, disc)
		}
		split[a.ApplicantID] = a.ServiceFeePaise
	}

	// Stored rows match, and re-pricing (PATCH with the same set) is stable.
	again, err := svc.UpdateDraft(ctx, acc.ID, res.Booking.ID, booking.UpdateInput{})
	if err != nil {
		t.Fatalf("re-price: %v", err)
	}
	for _, a := range again.Applications {
		if a.ServiceFeePaise != split[a.ApplicantID] {
			t.Fatalf("re-priced fee for %s = %d, want %d", a.ApplicantID, a.ServiceFeePaise, split[a.ApplicantID])
		}
	}
	var stored int64
	if err := pool.QueryRow(ctx, `SELECT sum(service_fee_paise + embassy_fee_paise) FROM applications WHERE booking_id=$1::uuid`,
		res.Booking.ID.String()).Scan(&stored); err != nil {
		t.Fatalf("sum: %v", err)
	}
	if stored != again.Booking.TotalAmountPaise {
		t.Fatalf("stored fees %d != total %d", stored, again.Booking.TotalAmountPaise)
	}
}

// TestPatchKeepsApplications (H6): a PATCH keeps existing applications (same
// id, documents, history) and only adds or removes the changed applicants,
// updating fees in place.
func TestPatchKeepsApplications(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	b := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	res := create(t, ctx, svc, acc, vtID, a.ID)
	appA := res.Applications[0]
	bookingID := res.Booking.ID

	// A trip document on a's application must survive edits.
	if _, err := pool.Exec(ctx, `
		INSERT INTO application_documents (application_id, document_type, s3_key, original_filename, mime_type, file_size_bytes)
		VALUES ($1::uuid, 'hotel_booking', $2, 'hotel.pdf', 'application/pdf', 10)`,
		appA.ID.String(), "itest/"+uuid.NewString()); err != nil {
		t.Fatalf("seed document: %v", err)
	}
	docs := func(appID uuid.UUID) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM application_documents WHERE application_id=$1::uuid`, appID.String()).Scan(&n); err != nil {
			t.Fatalf("count docs: %v", err)
		}
		return n
	}
	historyRows := func(appID uuid.UUID) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM application_state_history WHERE application_id=$1::uuid`, appID.String()).Scan(&n); err != nil {
			t.Fatalf("count history: %v", err)
		}
		return n
	}

	// Add b: a keeps its id and document; the 20% group discount now applies,
	// so a's fee is updated in place.
	added, err := svc.UpdateDraft(ctx, acc.ID, bookingID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{a.ID, b.ID}})
	if err != nil {
		t.Fatalf("add applicant: %v", err)
	}
	byApplicant := map[uuid.UUID]*domain.Application{}
	for _, app := range added.Applications {
		byApplicant[app.ApplicantID] = app
	}
	if byApplicant[a.ID] == nil || byApplicant[a.ID].ID != appA.ID {
		t.Fatalf("a's application id changed: %+v", byApplicant[a.ID])
	}
	if byApplicant[a.ID].ServiceFeePaise != 240000 {
		t.Fatalf("a's fee = %d, want 240000 after the group discount", byApplicant[a.ID].ServiceFeePaise)
	}
	if docs(appA.ID) != 1 || historyRows(appA.ID) != 1 {
		t.Fatalf("a's documents/history lost: docs=%d history=%d", docs(appA.ID), historyRows(appA.ID))
	}
	if sumFees(added.Applications) != added.Booking.TotalAmountPaise {
		t.Fatalf("fees %d != total %d", sumFees(added.Applications), added.Booking.TotalAmountPaise)
	}
	appB := byApplicant[b.ID]

	// A PATCH that changes nothing re-creates nothing.
	if _, err := svc.UpdateDraft(ctx, acc.ID, bookingID, booking.UpdateInput{}); err != nil {
		t.Fatalf("no-op patch: %v", err)
	}
	// Drop b: only b's application goes; a's fee returns to list price.
	dropped, err := svc.UpdateDraft(ctx, acc.ID, bookingID, booking.UpdateInput{ApplicantIDs: []uuid.UUID{a.ID}})
	if err != nil {
		t.Fatalf("drop applicant: %v", err)
	}
	if len(dropped.Applications) != 1 || dropped.Applications[0].ID != appA.ID || dropped.Applications[0].ServiceFeePaise != 300000 {
		t.Fatalf("after drop = %+v", dropped.Applications[0])
	}
	got, err := svc.Get(ctx, acc.ID, bookingID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Applications) != 1 || got.Applications[0].ID != appA.ID {
		t.Fatalf("stored applications = %d", len(got.Applications))
	}
	if _, err := svc.GetApplication(ctx, acc.ID, appB.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("dropped application still readable: %v", err)
	}
	if docs(appA.ID) != 1 || historyRows(appA.ID) != 1 {
		t.Fatalf("a's documents/history lost after drop")
	}
}

// TestUpdateDraftRepoGuards (C3): the repo refuses to apply an edit to a booking
// that left draft, or changed after the caller read it, even when the caller's
// own check passed on a stale read.
func TestUpdateDraftRepoGuards(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)
	bookings := postgres.NewBookingRepo(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	res := create(t, ctx, svc, acc, vtID, a.ID)
	read := *res.Booking
	appID := res.Applications[0].ID

	newApps := func() []*domain.Application {
		return []*domain.Application{{
			ApplicantID: makeApplicant(t, ctx, pool, acc.ID, adultDOB).ID, ServiceFeePaise: 1, EmbassyFeePaise: 1,
			DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
			InternalStatus: domain.AppStatusDraft, UserFacingStatus: domain.AppUserStatusDraft,
		}}
	}

	// Someone else edits first: the stale write is refused.
	if _, err := svc.UpdateDraft(ctx, acc.ID, read.ID, booking.UpdateInput{}); err != nil {
		t.Fatalf("first edit: %v", err)
	}
	b := read
	b.TotalAmountPaise = 2
	if err := bookings.UpdateDraft(ctx, &b, newApps(), read.UpdatedAt); !errors.Is(err, repo.ErrStale) {
		t.Fatalf("stale UpdateDraft = %v, want ErrStale", err)
	}

	// The booking moved into checkout: the write is refused and the
	// application is untouched.
	cur, err := bookings.GetByID(ctx, acc.ID, read.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE bookings SET status = 'awaiting_payment' WHERE id = $1::uuid`, read.ID.String()); err != nil {
		t.Fatalf("set status: %v", err)
	}
	setAppStatus(t, ctx, pool, appID, domain.AppStatusPaymentPending)
	b = *cur
	b.TotalAmountPaise = 2
	if err := bookings.UpdateDraft(ctx, &b, newApps(), cur.UpdatedAt); !errors.Is(err, repo.ErrInvalidState) {
		t.Fatalf("UpdateDraft on awaiting_payment = %v, want ErrInvalidState", err)
	}
	apps, err := bookings.ListApplications(ctx, acc.ID, read.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(apps) != 1 || apps[0].ID != appID || apps[0].InternalStatus != domain.AppStatusPaymentPending {
		t.Fatalf("applications changed: %+v", apps)
	}
}

// TestCancelDraftCancelsApplications (H1, D13): cancelling a draft booking
// cancels its applications in the same transaction (account actor, history
// written), so the applicants can be booked again.
func TestCancelDraftCancelsApplications(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	res := create(t, ctx, svc, acc, vtID, a.ID)

	cancelled, err := svc.Cancel(ctx, acc.ID, res.Booking.ID, "")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.Status != domain.BookingStatusCancelled || cancelled.CancelledAt == nil {
		t.Fatalf("cancelled booking = %+v", cancelled)
	}
	app, err := svc.GetApplication(ctx, acc.ID, res.Applications[0].ID)
	if err != nil {
		t.Fatalf("get app: %v", err)
	}
	if app.InternalStatus != domain.AppStatusCancelled || app.UserFacingStatus != domain.AppUserStatusClosed {
		t.Fatalf("application = %s/%s, want cancelled/closed", app.InternalStatus, app.UserFacingStatus)
	}
	var from, to string
	var byAccount bool
	if err := pool.QueryRow(ctx, `
		SELECT from_state::text, to_state::text, changed_by_account_id = $2::uuid
		FROM application_state_history WHERE application_id = $1::uuid ORDER BY changed_at DESC, id LIMIT 1`,
		app.ID.String(), acc.ID.String()).Scan(&from, &to, &byAccount); err != nil {
		t.Fatalf("history: %v", err)
	}
	if from != "draft" || to != "cancelled" || !byAccount {
		t.Fatalf("history = %s>%s byAccount=%v", from, to, byAccount)
	}

	// Cancelling again is a state conflict; the applicant can be rebooked.
	if _, err := svc.Cancel(ctx, acc.ID, res.Booking.ID, ""); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("second cancel = %v, want conflict", err)
	}
	create(t, ctx, svc, acc, vtID, a.ID)
}

// TestCancelRefusedAfterPayment (H1): the account cannot cancel a paid booking;
// nothing changes.
func TestCancelRefusedAfterPayment(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)
	res := create(t, ctx, svc, acc, vtID, a.ID)
	if _, err := pool.Exec(ctx, `UPDATE bookings SET status = 'paid' WHERE id = $1::uuid`, res.Booking.ID.String()); err != nil {
		t.Fatalf("set paid: %v", err)
	}
	setAppStatus(t, ctx, pool, res.Applications[0].ID, domain.AppStatusPaymentCompleted)

	if _, err := svc.Cancel(ctx, acc.ID, res.Booking.ID, "please"); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("cancel paid = %v, want conflict", err)
	}
	got, err := svc.Get(ctx, acc.ID, res.Booking.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Booking.Status != domain.BookingStatusPaid || got.Booking.CancelledAt != nil ||
		got.Applications[0].InternalStatus != domain.AppStatusPaymentCompleted {
		t.Fatalf("paid booking changed: %+v / %s", got.Booking, got.Applications[0].InternalStatus)
	}
}

// TestActiveApplicationRules (T4, D13): drafts never block booking an
// applicant; a post-payment active application does; terminal states
// (rejected, refund_initiated, …) do not, and moving a rejected application on
// to refund_initiated cannot clash with the re-application.
func TestActiveApplicationRules(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc := newService(pool)

	acc := makeAccount(t, ctx, pool)
	a := makeApplicant(t, ctx, pool, acc.ID, adultDOB)

	first := create(t, ctx, svc, acc, vtID, a.ID)
	create(t, ctx, svc, acc, vtID, a.ID) // a second draft is fine

	setAppStatus(t, ctx, pool, first.Applications[0].ID, domain.AppStatusPaymentCompleted)
	if _, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: []uuid.UUID{a.ID},
	}); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("booking over an active application = %v, want conflict", err)
	}

	setAppStatus(t, ctx, pool, first.Applications[0].ID, domain.AppStatusRejected)
	reapply := create(t, ctx, svc, acc, vtID, a.ID)
	setAppStatus(t, ctx, pool, reapply.Applications[0].ID, domain.AppStatusPaymentCompleted)
	// Refunding the rejected application must not clash with the active one.
	setAppStatus(t, ctx, pool, first.Applications[0].ID, domain.AppStatusRefundInitiated)
	setAppStatus(t, ctx, pool, first.Applications[0].ID, domain.AppStatusRefundCompleted)
}

// TestActiveIndexMatchesStateSets (T4): the partial unique index covers
// exactly state.CheckoutOrActiveStatuses.
func TestActiveIndexMatchesStateSets(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	var def string
	if err := pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'uq_one_active_app_per_applicant_destination'`).Scan(&def); err != nil {
		t.Fatalf("index: %v", err)
	}
	covered := map[domain.ApplicationInternalStatus]bool{}
	for _, st := range state.CheckoutOrActiveStatuses {
		covered[st] = true
	}
	all := []domain.ApplicationInternalStatus{
		domain.AppStatusDraft, domain.AppStatusDocumentsPending, domain.AppStatusPaymentPending,
		domain.AppStatusPaymentCompleted, domain.AppStatusInternalReview, domain.AppStatusQueryRaisedInternal,
		domain.AppStatusAdditionalInfoRequested, domain.AppStatusReadyForSubmission, domain.AppStatusSubmittedToEmbassy,
		domain.AppStatusEmbassyProcessing, domain.AppStatusDecisionReceived, domain.AppStatusApproved,
		domain.AppStatusRejected, domain.AppStatusVisaIssued, domain.AppStatusDelivered, domain.AppStatusClosed,
		domain.AppStatusOnHold, domain.AppStatusCancelled, domain.AppStatusRefundInitiated, domain.AppStatusRefundCompleted,
	}
	for _, st := range all {
		in := strings.Contains(def, "'"+string(st)+"'")
		if in != covered[st] {
			t.Errorf("status %s: in index = %v, in state.CheckoutOrActiveStatuses = %v\nindex: %s", st, in, covered[st], def)
		}
	}
}
