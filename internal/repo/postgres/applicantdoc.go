package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// ApplicantDocRepo is a Postgres-backed repo.ApplicantDocRepo. Account scoping
// is one-hop via applicant_documents → applicants.account_id.
type ApplicantDocRepo struct {
	pool *pgxpool.Pool
}

var _ repo.ApplicantDocRepo = (*ApplicantDocRepo)(nil)

// NewApplicantDocRepo returns a Postgres-backed applicant-document repository.
func NewApplicantDocRepo(pool *pgxpool.Pool) *ApplicantDocRepo {
	return &ApplicantDocRepo{pool: pool}
}

const applicantDocColumns = `
	id::text, applicant_id::text, document_type, s3_key, original_filename, mime_type,
	file_size_bytes, uploaded_at, scan_status, scan_completed_at,
	ocr_status, ocr_completed_at, ocr_data,
	verified_by_staff_user_id::text, verified_at, is_active`

// ownedByAccountApplicant is the one-hop ownership predicate for a document
// row aliased d, with the account bound to $2.
const ownedByAccountApplicant = `
	EXISTS (
		SELECT 1 FROM applicants a
		WHERE a.id = d.applicant_id AND a.account_id = $2::uuid AND a.deleted_at IS NULL
	)`

func (r *ApplicantDocRepo) Create(ctx context.Context, d *domain.ApplicantDocument) error {
	const sql = `
		INSERT INTO applicant_documents (
			id, applicant_id, document_type, s3_key, original_filename, mime_type,
			file_size_bytes, scan_status
		) VALUES (
			$1::uuid, $2::uuid, $3::applicant_doc_type, $4, $5, $6, $7, $8::document_scan_status
		)
		RETURNING uploaded_at, ocr_status, is_active`
	var ocrStatus string
	if err := r.pool.QueryRow(ctx, sql,
		d.ID.String(), d.ApplicantID.String(), string(d.DocumentType), d.S3Key,
		d.OriginalFilename, d.MimeType, d.FileSizeBytes, string(d.ScanStatus),
	).Scan(&d.UploadedAt, &ocrStatus, &d.IsActive); err != nil {
		return mapWriteErr(err)
	}
	d.OCRStatus = domain.DocumentOCRStatus(ocrStatus)
	return nil
}

func (r *ApplicantDocRepo) ListByApplicant(ctx context.Context, accountID, applicantID uuid.UUID) ([]*domain.ApplicantDocument, error) {
	q := `SELECT ` + applicantDocColumns + `
		FROM applicant_documents d
		WHERE d.applicant_id = $1::uuid AND d.is_active AND ` + ownedByAccountApplicant + `
		ORDER BY d.uploaded_at`
	rows, err := r.pool.Query(ctx, q, applicantID.String(), accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.ApplicantDocument
	for rows.Next() {
		d, err := scanApplicantDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *ApplicantDocRepo) GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicantDocument, error) {
	q := `SELECT ` + applicantDocColumns + `
		FROM applicant_documents d
		WHERE d.id = $1::uuid AND d.is_active AND ` + ownedByAccountApplicant
	return scanApplicantDoc(r.pool.QueryRow(ctx, q, id.String(), accountID.String()))
}

func (r *ApplicantDocRepo) UpdateScanResult(ctx context.Context, id uuid.UUID, status domain.DocumentScanStatus, completedAt time.Time) error {
	const q = `
		UPDATE applicant_documents
		SET scan_status = $2::document_scan_status, scan_completed_at = $3
		WHERE id = $1::uuid`
	ct, err := r.pool.Exec(ctx, q, id.String(), string(status), completedAt)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

func (r *ApplicantDocRepo) SoftDelete(ctx context.Context, accountID, id uuid.UUID) error {
	q := `
		UPDATE applicant_documents d
		SET is_active = false
		WHERE d.id = $1::uuid AND d.is_active AND ` + ownedByAccountApplicant
	ct, err := r.pool.Exec(ctx, q, id.String(), accountID.String())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

func (r *ApplicantDocRepo) ActivePassportExists(ctx context.Context, accountID, applicantID uuid.UUID) (bool, error) {
	const q = `
		SELECT EXISTS (
			SELECT 1 FROM applicant_documents d
			WHERE d.applicant_id = $1::uuid AND d.is_active
			  AND d.document_type = 'passport_scan'::applicant_doc_type
			  AND EXISTS (
				SELECT 1 FROM applicants a
				WHERE a.id = d.applicant_id AND a.account_id = $2::uuid AND a.deleted_at IS NULL
			  )
		)`
	var exists bool
	if err := r.pool.QueryRow(ctx, q, applicantID.String(), accountID.String()).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func scanApplicantDoc(row pgx.Row) (*domain.ApplicantDocument, error) {
	var (
		d        domain.ApplicantDocument
		idStr    string
		applStr  string
		docType  string
		scanSt   string
		ocrSt    string
		staffStr *string
	)
	err := row.Scan(
		&idStr, &applStr, &docType, &d.S3Key, &d.OriginalFilename, &d.MimeType,
		&d.FileSizeBytes, &d.UploadedAt, &scanSt, &d.ScanCompletedAt,
		&ocrSt, &d.OCRCompletedAt, &d.OCRData,
		&staffStr, &d.VerifiedAt, &d.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if d.ID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse applicant_document id: %w", err)
	}
	if d.ApplicantID, err = uuid.Parse(applStr); err != nil {
		return nil, fmt.Errorf("parse applicant id: %w", err)
	}
	d.DocumentType = domain.ApplicantDocType(docType)
	d.ScanStatus = domain.DocumentScanStatus(scanSt)
	d.OCRStatus = domain.DocumentOCRStatus(ocrSt)
	if staffStr != nil {
		sid, err := uuid.Parse(*staffStr)
		if err != nil {
			return nil, fmt.Errorf("parse staff id: %w", err)
		}
		d.VerifiedByStaffUserID = &sid
	}
	return &d, nil
}
