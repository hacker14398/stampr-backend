// Package document implements the authenticated account's application-document
// lifecycle (spec §2.7, §5.6): upload a supporting file, virus-scan it inline,
// store the clean copy, then list / get / download / delete. External storage
// and scanning sit behind the storage.Provider and scan.Scanner seams so the
// whole pipeline runs with no AWS or ClamAV.
package document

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

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/scan"
	"github.com/hacker14398/stampr-backend/internal/storage"
)

// Buckets names the three storage buckets a document moves between as it is
// scanned (spec §7.2).
type Buckets struct {
	Raw        string
	Clean      string
	Quarantine string
}

// Service runs the application-document lifecycle.
type Service struct {
	docs     repo.DocumentRepo
	bookings repo.BookingRepo
	storage  storage.Provider
	scanner  scan.Scanner
	buckets  Buckets
	maxBytes int64
	urlTTL   time.Duration
}

// NewService returns a document service.
func NewService(docs repo.DocumentRepo, bookings repo.BookingRepo, store storage.Provider, scanner scan.Scanner, buckets Buckets, maxBytes int64, urlTTL time.Duration) *Service {
	return &Service{docs: docs, bookings: bookings, storage: store, scanner: scanner, buckets: buckets, maxBytes: maxBytes, urlTTL: urlTTL}
}

// allowedDocTypes is the set of accepted application document types.
var allowedDocTypes = map[domain.ApplicationDocType]bool{
	domain.AppDocTravelItinerary:   true,
	domain.AppDocHotelBooking:      true,
	domain.AppDocFlightBooking:     true,
	domain.AppDocInvitationLetter:  true,
	domain.AppDocCoverLetter:       true,
	domain.AppDocSponsorDocuments:  true,
	domain.AppDocAdditionalSupport: true,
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

// Upload validates, stores, and inline-scans a document for one of the account's
// applications, returning the persisted document with its resolved scan status.
func (s *Service) Upload(ctx context.Context, accountID, applicationID uuid.UUID, in UploadInput) (*domain.ApplicationDocument, error) {
	docType := domain.ApplicationDocType(in.DocumentType)
	if !allowedDocTypes[docType] {
		return nil, apierr.ValidationFailed("unsupported document_type",
			[]apierr.FieldDetail{{Field: "document_type", Issue: "not a valid application document type"}})
	}

	// Ownership: the application must belong to the account (via its booking).
	if _, err := s.bookings.GetApplication(ctx, accountID, applicationID); err != nil {
		return nil, mapNotFound(err)
	}

	// Read the content (bounded) so we have the true size + bytes for scanning.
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

	// Content-based MIME check (authoritative over the declared part type).
	mime := sniffMIME(data)
	if !allowedMIME[mime] {
		return nil, apierr.UnsupportedMediaType("only PDF, JPEG, and PNG files are accepted")
	}

	docID := uuid.New()
	key := fmt.Sprintf("application/%s/%s/%s", applicationID, docID, safeName(in.Filename))

	if err := s.storage.Put(ctx, s.buckets.Raw, key, bytes.NewReader(data), int64(len(data)), mime); err != nil {
		return nil, apierr.DependencyFailure("could not store the uploaded file", err)
	}

	doc := &domain.ApplicationDocument{
		ID:               docID,
		ApplicationID:    applicationID,
		DocumentType:     docType,
		S3Key:            key,
		OriginalFilename: in.Filename,
		MimeType:         mime,
		FileSizeBytes:    int64(len(data)),
		ScanStatus:       domain.DocumentScanPending,
	}
	if err := s.docs.Create(ctx, doc); err != nil {
		return nil, mapConflict(err)
	}

	// Inline scan (synchronous behind the seam; the async worker follow-up moves
	// this off the request path).
	if err := s.scanAndPlace(ctx, doc, data); err != nil {
		return nil, err
	}
	return doc, nil
}

// scanAndPlace scans the buffered bytes and moves the object to its resting
// bucket, updating scan_status. A scan-engine failure leaves the object in raw
// with scan_status=error (client-visible, retryable).
func (s *Service) scanAndPlace(ctx context.Context, doc *domain.ApplicationDocument, data []byte) error {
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

// List returns the account's active documents for one of its applications.
func (s *Service) List(ctx context.Context, accountID, applicationID uuid.UUID) ([]*domain.ApplicationDocument, error) {
	if _, err := s.bookings.GetApplication(ctx, accountID, applicationID); err != nil {
		return nil, mapNotFound(err)
	}
	return s.docs.ListByApplication(ctx, accountID, applicationID)
}

// Get returns one of the account's documents.
func (s *Service) Get(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationDocument, error) {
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
	// http.DetectContentType appends "; charset=..." for text; take the type.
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

func mapConflict(err error) error {
	if errors.Is(err, repo.ErrConflict) {
		return apierr.Conflict("document already exists")
	}
	return err
}
