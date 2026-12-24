//go:build integration

package document_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/booking"
	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/document"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	scanfake "github.com/hacker14398/stampr-backend/internal/scan/fake"
	storagefake "github.com/hacker14398/stampr-backend/internal/storage/fake"
)

// Distinct country code from other packages' integration fixtures (parallel
// test packages share the DB).
const country = "ZZD"

const (
	rawBucket   = "raw"
	cleanBucket = "clean"
	quarBucket  = "quarantine"
)

// A minimal blob that http.DetectContentType classifies as application/pdf.
var cleanPDF = []byte("%PDF-1.4\nthis is a clean test pdf\n%%EOF")

// A PDF-typed blob carrying the EICAR test token (allowed MIME, infected scan).
var infectedPDF = []byte("%PDF-1.4\nEICAR-STANDARD-ANTIVIRUS-TEST-FILE\n%%EOF")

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

func newDocService(pool *pgxpool.Pool, maxBytes int64) (*document.Service, *storagefake.Provider) {
	store := storagefake.New()
	svc := document.NewService(
		postgres.NewDocumentRepo(pool),
		postgres.NewBookingRepo(pool),
		store,
		scanfake.New(),
		document.Buckets{Raw: rawBucket, Clean: cleanBucket, Quarantine: quarBucket},
		maxBytes,
		15*time.Minute,
	)
	return svc, store
}

func seedCatalogue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	cleanup(ctx, pool)
	t.Cleanup(func() { cleanup(context.Background(), pool) })

	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed exec: %v\nsql: %s", err, sql)
		}
	}
	exec(`INSERT INTO destinations (country_code, display_name, is_active, popularity_rank) VALUES ($1, 'Docland', true, 997)`, country)
	exec(`INSERT INTO visa_types (country_code, code, display_name, default_processing_days) VALUES ($1, 'tour', 'Doc Tour', 10)`, country)
	exec(`INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise)
		SELECT vt.id, 'normal'::processing_speed, 'adult'::age_band, 300000, 700000
		FROM visa_types vt WHERE vt.country_code = $1 AND vt.code = 'tour'`, country)

	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM visa_types WHERE country_code=$1 AND code='tour'`, country).Scan(&id); err != nil {
		t.Fatalf("fetch visa type id: %v", err)
	}
	return uuid.MustParse(id)
}

func cleanup(ctx context.Context, pool *pgxpool.Pool) {
	// application_documents cascade from applications; delete FK-ordered.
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
		Email:        fmt.Sprintf("doc-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9197%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

// makeApplication seeds an account + applicant + draft booking and returns the
// account and the booking's single application id.
func makeApplication(t *testing.T, ctx context.Context, pool *pgxpool.Pool, vtID uuid.UUID) (*domain.Account, uuid.UUID) {
	t.Helper()
	acc := makeAccount(t, ctx, pool)
	applicantRepo := postgres.NewApplicantRepo(pool, cipher())
	app := &domain.Applicant{
		AccountID:   acc.ID,
		FirstName:   "Test",
		LastName:    "Doc",
		DateOfBirth: time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC),
		Gender:      domain.GenderOther,
		Nationality: "IND",
	}
	if err := applicantRepo.Create(ctx, app); err != nil {
		t.Fatalf("create applicant: %v", err)
	}
	visaTypes := postgres.NewVisaTypeRepo(pool)
	pricer := catalogue.NewService(postgres.NewDestinationRepo(pool), visaTypes, postgres.NewPricingRepo(pool), 15*time.Minute)
	bsvc := booking.NewService(postgres.NewBookingRepo(pool), applicantRepo, visaTypes, pricer)
	res, err := bsvc.Create(ctx, acc.ID, booking.CreateInput{
		DestinationCountryCode: country,
		VisaTypeID:             vtID,
		ProcessingSpeed:        domain.ProcessingSpeedNormal,
		ApplicantIDs:           []uuid.UUID{app.ID},
	})
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	return acc, res.Applications[0].ID
}

func upload(ctx context.Context, svc *document.Service, accountID, appID uuid.UUID, docType string, content []byte) (*domain.ApplicationDocument, error) {
	return svc.Upload(ctx, accountID, appID, document.UploadInput{
		DocumentType: docType,
		Filename:     "doc.pdf",
		DeclaredMIME: "application/pdf",
		Size:         int64(len(content)),
		Content:      bytes.NewReader(content),
	})
}

func TestUploadCleanStoresAndLists(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, store := newDocService(pool, 10<<20)

	acc, appID := makeApplication(t, ctx, pool, vtID)

	doc, err := upload(ctx, svc, acc.ID, appID, "hotel_booking", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if doc.ScanStatus != domain.DocumentScanClean {
		t.Fatalf("scan_status = %s, want clean", doc.ScanStatus)
	}
	if !store.Has(cleanBucket, doc.S3Key) {
		t.Fatal("object not in clean bucket")
	}
	if store.Has(rawBucket, doc.S3Key) {
		t.Fatal("object still in raw bucket after clean scan")
	}

	list, err := svc.List(ctx, acc.ID, appID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != doc.ID {
		t.Fatalf("list = %d docs, want the uploaded one", len(list))
	}

	dl, err := svc.DownloadURL(ctx, acc.ID, doc.ID)
	if err != nil {
		t.Fatalf("download url: %v", err)
	}
	if dl.URL == "" || !dl.ExpiresAt.After(time.Now()) {
		t.Fatalf("bad download result: %+v", dl)
	}
}

func TestUploadInfectedQuarantines(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, store := newDocService(pool, 10<<20)

	acc, appID := makeApplication(t, ctx, pool, vtID)

	doc, err := upload(ctx, svc, acc.ID, appID, "sponsor_documents", infectedPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if doc.ScanStatus != domain.DocumentScanInfected {
		t.Fatalf("scan_status = %s, want infected", doc.ScanStatus)
	}
	if !store.Has(quarBucket, doc.S3Key) {
		t.Fatal("object not in quarantine bucket")
	}
	if store.Has(rawBucket, doc.S3Key) || store.Has(cleanBucket, doc.S3Key) {
		t.Fatal("infected object present in raw/clean bucket")
	}

	// An infected document is not downloadable.
	if _, err := svc.DownloadURL(ctx, acc.ID, doc.ID); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("download of infected = %v, want conflict", err)
	}
}

func TestUploadRejectsOversizeAndBadMIME(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	acc, appID := makeApplication(t, ctx, pool, vtID)

	// Oversize: a 10-byte cap with a larger PDF.
	small, _ := newDocService(pool, 10)
	if _, err := upload(ctx, small, acc.ID, appID, "hotel_booking", cleanPDF); !apierr.Is(err, apierr.CodePayloadTooLarge) {
		t.Fatalf("oversize = %v, want payload_too_large", err)
	}

	// Unsupported MIME: plain text sniffs as text/plain.
	svc, _ := newDocService(pool, 10<<20)
	if _, err := upload(ctx, svc, acc.ID, appID, "cover_letter", []byte("just some plain text, not a pdf")); !apierr.Is(err, apierr.CodeUnsupportedMediaType) {
		t.Fatalf("bad mime = %v, want unsupported_media_type", err)
	}
}

func TestDeleteSoftDeletes(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newDocService(pool, 10<<20)

	acc, appID := makeApplication(t, ctx, pool, vtID)
	doc, err := upload(ctx, svc, acc.ID, appID, "flight_booking", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	if err := svc.Delete(ctx, acc.ID, doc.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	list, err := svc.List(ctx, acc.ID, appID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("list = %d after delete, want 0", len(list))
	}
	if _, err := svc.Get(ctx, acc.ID, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("get after delete = %v, want not_found", err)
	}
}

func TestOwnershipScoping(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	vtID := seedCatalogue(t, ctx, pool)
	svc, _ := newDocService(pool, 10<<20)

	owner, appID := makeApplication(t, ctx, pool, vtID)
	other := makeAccount(t, ctx, pool)

	doc, err := upload(ctx, svc, owner.ID, appID, "hotel_booking", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	if _, err := svc.Upload(ctx, other.ID, appID, document.UploadInput{
		DocumentType: "hotel_booking", Filename: "x.pdf", Size: int64(len(cleanPDF)), Content: bytes.NewReader(cleanPDF),
	}); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner upload = %v, want not_found", err)
	}
	if _, err := svc.Get(ctx, other.ID, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner get = %v, want not_found", err)
	}
	if err := svc.Delete(ctx, other.ID, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner delete = %v, want not_found", err)
	}
}
