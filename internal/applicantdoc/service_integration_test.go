//go:build integration

package applicantdoc_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/applicantdoc"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/document"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	scanfake "github.com/hacker14398/stampr-backend/internal/scan/fake"
	storagefake "github.com/hacker14398/stampr-backend/internal/storage/fake"
)

const (
	rawBucket   = "raw"
	cleanBucket = "clean"
	quarBucket  = "quarantine"
)

var cleanPDF = []byte("%PDF-1.4\nthis is a clean test pdf\n%%EOF")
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

func newDocService(pool *pgxpool.Pool, maxBytes int64) (*applicantdoc.Service, *storagefake.Provider) {
	store := storagefake.New()
	svc := applicantdoc.NewService(
		postgres.NewApplicantDocRepo(pool),
		postgres.NewApplicantRepo(pool, cipher()),
		store,
		scanfake.New(),
		document.Buckets{Raw: rawBucket, Clean: cleanBucket, Quarantine: quarBucket},
		maxBytes,
		15*time.Minute,
	)
	return svc, store
}

// makeApplicant creates a fresh account + applicant and registers FK-ordered
// cleanup. Returns the account id and applicant id.
func makeApplicant(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (accountID, applicantID uuid.UUID) {
	t.Helper()
	accounts := postgres.NewAccountRepo(pool)
	hash, err := password.Hash("supersecret123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	acc := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("adoc-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9196%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, acc); err != nil {
		t.Fatalf("create account: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM applicant_documents d USING applicants a WHERE d.applicant_id = a.id AND a.account_id = $1`, acc.ID)
		_, _ = pool.Exec(bg, `DELETE FROM applicants WHERE account_id = $1`, acc.ID)
		_, _ = pool.Exec(bg, `DELETE FROM accounts WHERE id = $1`, acc.ID)
	})

	applicants := postgres.NewApplicantRepo(pool, cipher())
	app := &domain.Applicant{
		AccountID:   acc.ID,
		FirstName:   "Test",
		LastName:    "Identity",
		DateOfBirth: time.Date(1990, 5, 10, 0, 0, 0, 0, time.UTC),
		Gender:      domain.GenderOther,
		Nationality: "IND",
	}
	if err := applicants.Create(ctx, app); err != nil {
		t.Fatalf("create applicant: %v", err)
	}
	return acc.ID, app.ID
}

func upload(ctx context.Context, svc *applicantdoc.Service, accountID, applicantID uuid.UUID, docType string, content []byte) (*domain.ApplicantDocument, error) {
	return svc.Upload(ctx, accountID, applicantID, applicantdoc.UploadInput{
		DocumentType: docType,
		Filename:     "doc.pdf",
		DeclaredMIME: "application/pdf",
		Size:         int64(len(content)),
		Content:      bytes.NewReader(content),
	})
}

func TestUploadPassportCleanStores(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, store := newDocService(pool, 10<<20)
	acc, app := makeApplicant(t, ctx, pool)

	doc, err := upload(ctx, svc, acc, app, "passport_scan", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if doc.ScanStatus != domain.DocumentScanClean {
		t.Fatalf("scan_status = %s, want clean", doc.ScanStatus)
	}
	if doc.OCRStatus != domain.DocumentOCRNotApplicable {
		t.Fatalf("ocr_status = %s, want not_applicable (OCR deferred)", doc.OCRStatus)
	}
	if !store.Has(cleanBucket, doc.S3Key) || store.Has(rawBucket, doc.S3Key) {
		t.Fatal("clean object not in clean bucket / still in raw")
	}

	list, err := svc.List(ctx, acc, app)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != doc.ID {
		t.Fatalf("list = %d docs, want the uploaded one", len(list))
	}
	dl, err := svc.DownloadURL(ctx, acc, doc.ID)
	if err != nil || dl.URL == "" {
		t.Fatalf("download url: %v / %q", err, dl)
	}
}

func TestSecondPassportConflicts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, _ := newDocService(pool, 10<<20)
	acc, app := makeApplicant(t, ctx, pool)

	if _, err := upload(ctx, svc, acc, app, "passport_scan", cleanPDF); err != nil {
		t.Fatalf("first passport: %v", err)
	}
	if _, err := upload(ctx, svc, acc, app, "passport_scan", cleanPDF); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("second passport = %v, want conflict", err)
	}
	// A different document type is unaffected by the passport rule.
	if _, err := upload(ctx, svc, acc, app, "photo", cleanPDF); err != nil {
		t.Fatalf("photo upload: %v", err)
	}
}

func TestInfectedQuarantines(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, store := newDocService(pool, 10<<20)
	acc, app := makeApplicant(t, ctx, pool)

	doc, err := upload(ctx, svc, acc, app, "bank_statement", infectedPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if doc.ScanStatus != domain.DocumentScanInfected {
		t.Fatalf("scan_status = %s, want infected", doc.ScanStatus)
	}
	if !store.Has(quarBucket, doc.S3Key) || store.Has(rawBucket, doc.S3Key) || store.Has(cleanBucket, doc.S3Key) {
		t.Fatal("infected object misplaced")
	}
	if _, err := svc.DownloadURL(ctx, acc, doc.ID); !apierr.Is(err, apierr.CodeConflict) {
		t.Fatalf("download of infected = %v, want conflict", err)
	}
}

func TestDeleteSoftDeletes(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, _ := newDocService(pool, 10<<20)
	acc, app := makeApplicant(t, ctx, pool)

	doc, err := upload(ctx, svc, acc, app, "pan_card", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.Delete(ctx, acc, doc.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	list, err := svc.List(ctx, acc, app)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("list = %d after delete, want 0", len(list))
	}
	if _, err := svc.Get(ctx, acc, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("get after delete = %v, want not_found", err)
	}
}

func TestOwnershipScoping(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	svc, _ := newDocService(pool, 10<<20)
	owner, app := makeApplicant(t, ctx, pool)
	other, _ := makeApplicant(t, ctx, pool)

	doc, err := upload(ctx, svc, owner, app, "photo", cleanPDF)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	if _, err := upload(ctx, svc, other, app, "photo", cleanPDF); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner upload = %v, want not_found", err)
	}
	if _, err := svc.Get(ctx, other, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner get = %v, want not_found", err)
	}
	if err := svc.Delete(ctx, other, doc.ID); !apierr.Is(err, apierr.CodeNotFound) {
		t.Fatalf("non-owner delete = %v, want not_found", err)
	}
}
