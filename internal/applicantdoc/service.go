// Package applicantdoc implements the authenticated account's applicant-document
// lifecycle (spec §2.3, §5.6): upload an identity file to an applicant, virus-
// scan it inline, store the clean copy, then list / get / download / delete. It
// reuses the storage.Provider and scan.Scanner seams (and document.Buckets) from
// the application-documents feature, so the pipeline runs with no AWS or ClamAV.
// Passport OCR is deferred (schema columns exist but are inert).
package applicantdoc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/document"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/scan"
	"github.com/hacker14398/stampr-backend/internal/storage"
)

// Service runs the applicant-document lifecycle.
type Service struct {
	docs       repo.ApplicantDocRepo
	applicants repo.ApplicantRepo
	storage    storage.Provider
	scanner    scan.Scanner
	buckets    document.Buckets
	maxBytes   int64
	urlTTL     time.Duration
}

// NewService returns an applicant-document service.
func NewService(docs repo.ApplicantDocRepo, applicants repo.ApplicantRepo, store storage.Provider, scanner scan.Scanner, buckets document.Buckets, maxBytes int64, urlTTL time.Duration) *Service {
	return &Service{docs: docs, applicants: applicants, storage: store, scanner: scanner, buckets: buckets, maxBytes: maxBytes, urlTTL: urlTTL}
}

// allowedDocTypes is the set of accepted applicant document types.
var allowedDocTypes = map[domain.ApplicantDocType]bool{
	domain.ApplicantDocPassportScan:  true,
	domain.ApplicantDocPhoto:         true,
	domain.ApplicantDocAddressProof:  true,
	domain.ApplicantDocEmploymentLtr: true,
	domain.ApplicantDocBankStatement: true,
	domain.ApplicantDocITR:           true,
	domain.ApplicantDocPANCard:       true,
	domain.ApplicantDocAadhaar:       true,
	domain.ApplicantDocEducationCert: true,
}

// allowedMIME is the content-type allowlist (matched against the sniffed type).
var allowedMIME = map[string]bool{
	"application/pdf": true,
	"image/jpeg":      true,
	"image/png":       true,
}

// UploadInput is the validated input to upload a document.
type UploadInput struct {
	DocumentType string
	Filename     string
	DeclaredMIME string
	Size         int64
	Content      io.Reader
}

// Upload validates, stores, and inline-scans an identity document for one of the
// account's applicants, returning the persisted document with its resolved scan
// status. At most one active passport is allowed per applicant.
func (s *Service) Upload(ctx context.Context, accountID, applicantID uuid.UUID, in UploadInput) (*domain.ApplicantDocument, error) {
	docType := domain.ApplicantDocType(in.DocumentType)
	if !allowedDocTypes[docType] {
		return nil, apierr.ValidationFailed("unsupported document_type",
			[]apierr.FieldDetail{{Field: "document_type", Issue: "not a valid applicant document type"}})
	}

	// Ownership: the applicant must belong to the account.
	if _, err := s.applicants.GetByID(ctx, accountID, applicantID); err != nil {
		return nil, mapNotFound(err)
	}

	data, err := io.ReadAll(io.LimitReader(in.Content, s.maxBytes+1))
	if err != nil {
		return nil, apierr.ValidationFailed("could not read uploaded file", nil)
	}
	if len(data) == 0 {
		return nil, apierr.ValidationFailed("uploaded file is empty",
			[]apierr.FieldDetail{{Field: "file", Issue: "must not be empty"}})
	}
	if int64(len(data)) > s.maxBytes {
		return nil, apierr.PayloadTooLarge(fmt.Sprintf("file exceeds the %d byte limit", s.maxBytes))
	}

	mime := sniffMIME(data)
	if !allowedMIME[mime] {
		return nil, apierr.UnsupportedMediaType("only PDF, JPEG, and PNG files are accepted")
	}

	// One-passport pre-check (the partial unique index is the race backstop).
	if docType == domain.ApplicantDocPassportScan {
		exists, err := s.docs.ActivePassportExists(ctx, accountID, applicantID)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, apierr.Conflict("an active passport already exists for this applicant")
		}
	}

	docID := uuid.New()
	key := fmt.Sprintf("applicant/%s/%s/%s", applicantID, docID, safeName(in.Filename))

	if err := s.storage.Put(ctx, s.buckets.Raw, key, bytes.NewReader(data), int64(len(data)), mime); err != nil {
		return nil, apierr.DependencyFailure("could not store the uploaded file", err)
	}

	doc := &domain.ApplicantDocument{
		ID:               docID,
		ApplicantID:      applicantID,
		DocumentType:     docType,
		S3Key:            key,
		OriginalFilename: in.Filename,
		MimeType:         mime,
		FileSizeBytes:    int64(len(data)),
		ScanStatus:       domain.DocumentScanPending,
	}
	if err := s.docs.Create(ctx, doc); err != nil {
		// Roll back the stored object so a conflict leaves no orphan.
		_ = s.storage.Delete(ctx, s.buckets.Raw, key)
		if errors.Is(err, repo.ErrConflict) {
			return nil, apierr.Conflict("an active passport already exists for this applicant")
		}
		return nil, err
	}

	if err := s.scanAndPlace(ctx, doc, data); err != nil {
		return nil, err
	}
	return doc, nil
}

// scanAndPlace scans the buffered bytes and moves the object to its resting
// bucket, updating scan_status. A scan-engine failure leaves the object in raw
// with scan_status=error.
func (s *Service) scanAndPlace(ctx context.Context, doc *domain.ApplicantDocument, data []byte) error {
	now := time.Now().UTC()
	res, err := s.scanner.Scan(ctx, bytes.NewReader(data))
	if err != nil {
		if uerr := s.docs.UpdateScanResult(ctx, doc.ID, domain.DocumentScanError, now); uerr != nil {
			return uerr
		}
		doc.ScanStatus = domain.DocumentScanError
		doc.ScanCompletedAt = &now
		return nil
	}

	dst := s.buckets.Clean
	status := domain.DocumentScanClean
	if !res.Clean {
		dst = s.buckets.Quarantine
		status = domain.DocumentScanInfected
	}
	if err := s.storage.Copy(ctx, s.buckets.Raw, doc.S3Key, dst, doc.S3Key); err != nil {
		return apierr.DependencyFailure("could not move the scanned file", err)
	}
	if err := s.storage.Delete(ctx, s.buckets.Raw, doc.S3Key); err != nil {
		return apierr.DependencyFailure("could not clean up the raw file", err)
	}
	if err := s.docs.UpdateScanResult(ctx, doc.ID, status, now); err != nil {
		return err
	}
	doc.ScanStatus = status
	doc.ScanCompletedAt = &now
	return nil
}

// List returns the account's active documents for one of its applicants.
func (s *Service) List(ctx context.Context, accountID, applicantID uuid.UUID) ([]*domain.ApplicantDocument, error) {
	if _, err := s.applicants.GetByID(ctx, accountID, applicantID); err != nil {
		return nil, mapNotFound(err)
	}
	return s.docs.ListByApplicant(ctx, accountID, applicantID)
}

// Get returns one of the account's documents.
func (s *Service) Get(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicantDocument, error) {
	d, err := s.docs.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	return d, nil
}

// DownloadResult is a time-limited download URL.
type DownloadResult struct {
	URL       string
	ExpiresAt time.Time
}

// DownloadURL returns a presigned URL for a clean document; other scan states
// are not downloadable.
func (s *Service) DownloadURL(ctx context.Context, accountID, id uuid.UUID) (*DownloadResult, error) {
	d, err := s.docs.GetByID(ctx, accountID, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if d.ScanStatus != domain.DocumentScanClean {
		return nil, apierr.Conflict("document is not available for download until it passes scanning")
	}
	url, err := s.storage.PresignGetURL(ctx, s.buckets.Clean, d.S3Key, s.urlTTL)
	if err != nil {
		return nil, apierr.DependencyFailure("could not generate a download URL", err)
	}
	return &DownloadResult{URL: url, ExpiresAt: time.Now().UTC().Add(s.urlTTL)}, nil
}

// Delete soft-deletes one of the account's documents.
func (s *Service) Delete(ctx context.Context, accountID, id uuid.UUID) error {
	if err := s.docs.SoftDelete(ctx, accountID, id); err != nil {
		return mapNotFound(err)
	}
	return nil
}

// sniffMIME returns the content-detected media type from the leading bytes.
func sniffMIME(data []byte) string {
	ct, _, _ := strings.Cut(http.DetectContentType(data), ";")
	return ct
}

// safeName reduces a client filename to its base component for the storage key.
func safeName(name string) string {
	base := filepath.Base(name)
	if base == "." || base == "/" || base == "" {
		return "file"
	}
	return base
}

func mapNotFound(err error) error {
	if errors.Is(err, repo.ErrNotFound) {
		return apierr.NotFound("document not found")
	}
	return err
}
