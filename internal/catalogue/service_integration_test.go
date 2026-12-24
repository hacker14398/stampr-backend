//go:build integration

package catalogue_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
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

func newService(pool *pgxpool.Pool) *catalogue.Service {
	return catalogue.NewService(
		postgres.NewDestinationRepo(pool),
		postgres.NewVisaTypeRepo(pool),
		postgres.NewPricingRepo(pool),
		15*time.Minute,
	)
}

// seedTestCatalogue inserts an isolated fixture (country codes ZZZ active, ZZY
// inactive) and registers cleanup. ZZZ/tour has adult+minor normal pricing with
// a 20% group discount for parties of 2+.
func seedTestCatalogue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	cleanupTestCatalogue(ctx, pool)
	t.Cleanup(func() { cleanupTestCatalogue(context.Background(), pool) })

	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed exec: %v\nsql: %s", err, sql)
		}
	}
	exec(`INSERT INTO destinations (country_code, display_name, is_active, popularity_rank) VALUES ('ZZZ', 'Testland', true, 999)`)
	exec(`INSERT INTO destinations (country_code, display_name, is_active) VALUES ('ZZY', 'Hiddenland', false)`)
	exec(`INSERT INTO visa_types (country_code, code, display_name, default_processing_days) VALUES ('ZZZ', 'tour', 'Test Tour', 10)`)
	exec(`INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise, min_applicants_for_group_discount, group_discount_percent)
		SELECT vt.id, p.speed::processing_speed, p.age::age_band, p.s, p.e, 2, 20
		FROM visa_types vt
		CROSS JOIN (VALUES ('normal', 'adult', 300000, 700000), ('normal', 'minor', 150000, 400000)) AS p(speed, age, s, e)
		WHERE vt.country_code = 'ZZZ' AND vt.code = 'tour'`)
}

func cleanupTestCatalogue(ctx context.Context, pool *pgxpool.Pool) {
	// Pricing cascades when its visa types are removed.
	_, _ = pool.Exec(ctx, `DELETE FROM visa_types WHERE country_code IN ('ZZZ', 'ZZY')`)
	_, _ = pool.Exec(ctx, `DELETE FROM destinations WHERE country_code IN ('ZZZ', 'ZZY')`)
}

func TestListAndDetail(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedTestCatalogue(t, ctx, pool)
	svc := newService(pool)

	res, err := svc.ListDestinations(ctx, catalogue.ListInput{Search: "ZZZ"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("list len = %d, want 1", len(res.Items))
	}
	it := res.Items[0]
	if it.CountryCode != "ZZZ" {
		t.Fatalf("country_code = %q", it.CountryCode)
	}
	if it.VisaTypesCount != 1 {
		t.Fatalf("visa_types_count = %d, want 1", it.VisaTypesCount)
	}
	if it.StartingPricePaise == nil || *it.StartingPricePaise != 550000 {
		t.Fatalf("starting_price_paise = %v, want 550000", it.StartingPricePaise)
	}

	// Inactive destinations are never listed or fetched.
	hidden, err := svc.ListDestinations(ctx, catalogue.ListInput{Search: "Hiddenland"})
	if err != nil {
		t.Fatalf("list hidden: %v", err)
	}
	if len(hidden.Items) != 0 {
		t.Fatalf("inactive destination should not be listed, got %d", len(hidden.Items))
	}
	if _, err := svc.GetDestination(ctx, "ZZY"); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("inactive GetDestination = %v, want not_found", err)
	}

	// Detail includes the active visa type.
	detail, err := svc.GetDestination(ctx, "ZZZ")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if len(detail.VisaTypes) != 1 || detail.VisaTypes[0].Code != "tour" {
		t.Fatalf("detail visa types = %+v", detail.VisaTypes)
	}
}

func TestVisaTypeDetail(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedTestCatalogue(t, ctx, pool)
	svc := newService(pool)

	vt, err := svc.GetVisaType(ctx, "ZZZ", "tour")
	if err != nil {
		t.Fatalf("get visa type: %v", err)
	}
	if len(vt.Pricing) != 2 {
		t.Fatalf("pricing rows = %d, want 2", len(vt.Pricing))
	}
}

func TestQuoteMath(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedTestCatalogue(t, ctx, pool)
	svc := newService(pool)

	// One adult + one minor: differential pricing, party of 2 hits the discount.
	q, err := svc.Quote(ctx, "ZZZ", "tour", catalogue.QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeedNormal,
		Applicants: []catalogue.QuoteApplicant{
			{AgeBand: domain.AgeBandAdult},
			{AgeBand: domain.AgeBandMinor},
		},
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if q.SubtotalPaise != 1550000 { // (300000+700000) + (150000+400000)
		t.Fatalf("subtotal = %d, want 1550000", q.SubtotalPaise)
	}
	if q.GroupDiscountPaise != 90000 { // 20% of service fees (300000+150000)
		t.Fatalf("group_discount = %d, want 90000", q.GroupDiscountPaise)
	}
	if q.TotalPaise != 1460000 {
		t.Fatalf("total = %d, want 1460000", q.TotalPaise)
	}
	if q.Currency != "INR" {
		t.Fatalf("currency = %q", q.Currency)
	}

	// One adult only: below the group-discount threshold, no discount.
	solo, err := svc.Quote(ctx, "ZZZ", "tour", catalogue.QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeedNormal,
		Applicants:      []catalogue.QuoteApplicant{{AgeBand: domain.AgeBandAdult}},
	})
	if err != nil {
		t.Fatalf("solo quote: %v", err)
	}
	if solo.GroupDiscountPaise != 0 {
		t.Fatalf("solo discount = %d, want 0", solo.GroupDiscountPaise)
	}
	if solo.TotalPaise != 1000000 {
		t.Fatalf("solo total = %d, want 1000000", solo.TotalPaise)
	}
}

func TestQuoteAndDetailNotFound(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedTestCatalogue(t, ctx, pool)
	svc := newService(pool)

	if _, err := svc.GetDestination(ctx, "QQQ"); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("unknown destination = %v, want not_found", err)
	}
	if _, err := svc.GetVisaType(ctx, "ZZZ", "nope"); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("unknown visa type = %v, want not_found", err)
	}
	if _, err := svc.Quote(ctx, "ZZZ", "nope", catalogue.QuoteInput{
		ProcessingSpeed: domain.ProcessingSpeedNormal,
		Applicants:      []catalogue.QuoteApplicant{{AgeBand: domain.AgeBandAdult}},
	}); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("quote unknown visa type = %v, want not_found", err)
	}
}
