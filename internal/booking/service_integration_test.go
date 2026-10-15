//go:build integration

package booking_test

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
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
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
		Email:        fmt.Sprintf("bk-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000),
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
	if fees[adult.ID] != [2]int64{300000, 700000} {
		t.Fatalf("adult fees = %v", fees[adult.ID])
	}
	if fees[minor.ID] != [2]int64{150000, 400000} {
		t.Fatalf("minor fees = %v", fees[minor.ID])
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

	// b already has an active application.
	if _, err := svc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: "ZZB", VisaTypeID: vtID, ProcessingSpeed: domain.ProcessingSpeedNormal,
		ApplicantIDs: []uuid.UUID{b.ID},
	}); err != nil {
		t.Fatalf("first booking: %v", err)
	}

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
