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

// DocumentRepo is a Postgres-backed repo.DocumentRepo. Account scoping is via
// the two-hop EXISTS join application → booking → account (applications carry
// no account_id).
type DocumentRepo struct {
	pool *pgxpool.Pool
}

var _ repo.DocumentRepo = (*DocumentRepo)(nil)

// NewDocumentRepo returns a Postgres-backed document repository.
func NewDocumentRepo(pool *pgxpool.Pool) *DocumentRepo {
	return &DocumentRepo{pool: pool}
}

const documentColumns = `
	id::text, application_id::text, document_type, s3_key, original_filename, mime_type,
	file_size_bytes, uploaded_at, scan_status, scan_completed_at,
	verified_by_staff_user_id::text, verified_at, is_active`

// ownedByAccount is the two-hop ownership predicate for a document row aliased d.
const ownedByAccount = `
	EXISTS (
		SELECT 1 FROM applications a
		JOIN bookings b ON b.id = a.booking_id
		WHERE a.id = d.application_id AND b.account_id = $2::uuid
	)`

func (r *DocumentRepo) Create(ctx context.Context, d *domain.ApplicationDocument) error {
	const sql = `
		INSERT INTO application_documents (
			id, application_id, document_type, s3_key, original_filename, mime_type,
			file_size_bytes, scan_status
		) VALUES (
			$1::uuid, $2::uuid, $3::application_doc_type, $4, $5, $6, $7, $8::document_scan_status
		)
		RETURNING uploaded_at, is_active`
	if err := r.pool.QueryRow(ctx, sql,
		d.ID.String(), d.ApplicationID.String(), string(d.DocumentType), d.S3Key,
		d.OriginalFilename, d.MimeType, d.FileSizeBytes, string(d.ScanStatus),
	).Scan(&d.UploadedAt, &d.IsActive); err != nil {
		return mapWriteErr(err)
	}
	return nil
}

func (r *DocumentRepo) ListByApplication(ctx context.Context, accountID, applicationID uuid.UUID) ([]*domain.ApplicationDocument, error) {
	q := `SELECT ` + documentColumns + `
		FROM application_documents d
		WHERE d.application_id = $1::uuid AND d.is_active AND ` + ownedByAccount + `
		ORDER BY d.uploaded_at`
	rows, err := r.pool.Query(ctx, q, applicationID.String(), accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.ApplicationDocument
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *DocumentRepo) GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.ApplicationDocument, error) {
	q := `SELECT ` + documentColumns + `
		FROM application_documents d
		WHERE d.id = $1::uuid AND d.is_active AND ` + ownedByAccount
	return scanDocument(r.pool.QueryRow(ctx, q, id.String(), accountID.String()))
}

func (r *DocumentRepo) UpdateScanResult(ctx context.Context, id uuid.UUID, status domain.DocumentScanStatus, completedAt time.Time) error {
	const q = `
		UPDATE application_documents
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

func (r *DocumentRepo) SoftDelete(ctx context.Context, accountID, id uuid.UUID) error {
	q := `
		UPDATE application_documents d
		SET is_active = false
		WHERE d.id = $1::uuid AND d.is_active AND ` + ownedByAccount
	ct, err := r.pool.Exec(ctx, q, id.String(), accountID.String())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

func scanDocument(row pgx.Row) (*domain.ApplicationDocument, error) {
	var (
		d        domain.ApplicationDocument
		idStr    string
		appStr   string
		docType  string
		status   string
		staffStr *string
	)
	err := row.Scan(
		&idStr, &appStr, &docType, &d.S3Key, &d.OriginalFilename, &d.MimeType,
		&d.FileSizeBytes, &d.UploadedAt, &status, &d.ScanCompletedAt,
		&staffStr, &d.VerifiedAt, &d.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	if d.ID, err = uuid.Parse(idStr); err != nil {
		return nil, fmt.Errorf("parse document id: %w", err)
	}
	if d.ApplicationID, err = uuid.Parse(appStr); err != nil {
		return nil, fmt.Errorf("parse application id: %w", err)
	}
	d.DocumentType = domain.ApplicationDocType(docType)
	d.ScanStatus = domain.DocumentScanStatus(status)
	if staffStr != nil {
		sid, err := uuid.Parse(*staffStr)
		if err != nil {
			return nil, fmt.Errorf("parse staff id: %w", err)
		}
		d.VerifiedByStaffUserID = &sid
	}
	return &d, nil
}
