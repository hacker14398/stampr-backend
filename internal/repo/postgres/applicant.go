package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/fieldcrypt"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// ApplicantRepo is a Postgres-backed repo.ApplicantRepo. It encrypts the
// passport number with the injected cipher on write and never decrypts on read
// (reads expose only last4).
type ApplicantRepo struct {
	pool   *pgxpool.Pool
	cipher fieldcrypt.Cipher
}

var _ repo.ApplicantRepo = (*ApplicantRepo)(nil)

// NewApplicantRepo returns a Postgres-backed applicant repository.
func NewApplicantRepo(pool *pgxpool.Pool, cipher fieldcrypt.Cipher) *ApplicantRepo {
	return &ApplicantRepo{pool: pool, cipher: cipher}
}

// applicantColumns is the read projection (no encrypted blob, no blind index).
const applicantColumns = `
	id::text, account_id::text, first_name, middle_name, last_name,
	date_of_birth, gender, nationality,
	passport_number_last4, passport_expiry_date, passport_issuing_country,
	phone, email::text, address, created_at, updated_at, deleted_at`

func (r *ApplicantRepo) Create(ctx context.Context, a *domain.Applicant) error {
	enc, hash, last4, err := r.encryptPassport(a)
	if err != nil {
		return err
	}
	addr, err := marshalAddress(a.Address)
	if err != nil {
		return err
	}

	const q = `
		INSERT INTO applicants (
			account_id, first_name, middle_name, last_name, date_of_birth, gender, nationality,
			passport_number_enc, passport_number_hash, passport_number_last4,
			passport_expiry_date, passport_issuing_country, phone, email, address
		) VALUES (
			$1::uuid, $2, $3, $4, $5, $6::gender, $7,
			$8, $9, $10, $11, $12, $13, $14, $15::jsonb
		)
		RETURNING id::text, created_at, updated_at`

	var idStr string
	err = r.pool.QueryRow(ctx, q,
		a.AccountID.String(), a.FirstName, a.MiddleName, a.LastName, a.DateOfBirth, string(a.Gender), a.Nationality,
		enc, hash, last4, a.PassportExpiryDate, a.PassportIssuingCountry, a.Phone, a.Email, addr,
	).Scan(&idStr, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return mapWriteErr(err)
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse applicant id: %w", err)
	}
	a.ID = id
	a.PassportNumberLast4 = last4
	return nil
}

func (r *ApplicantRepo) GetByID(ctx context.Context, accountID, id uuid.UUID) (*domain.Applicant, error) {
	q := `SELECT ` + applicantColumns + `
		FROM applicants
		WHERE id = $1::uuid AND account_id = $2::uuid AND deleted_at IS NULL`
	return scanApplicant(r.pool.QueryRow(ctx, q, id.String(), accountID.String()))
}

func (r *ApplicantRepo) ListByAccount(ctx context.Context, accountID uuid.UUID) ([]*domain.Applicant, error) {
	q := `SELECT ` + applicantColumns + `
		FROM applicants
		WHERE account_id = $1::uuid AND deleted_at IS NULL
		ORDER BY created_at DESC`
	rows, err := r.pool.Query(ctx, q, accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.Applicant
	for rows.Next() {
		a, err := scanApplicant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *ApplicantRepo) Update(ctx context.Context, a *domain.Applicant) error {
	addr, err := marshalAddress(a.Address)
	if err != nil {
		return err
	}

	// Non-passport fields are always written; the passport columns are only
	// touched when the caller supplied a new number (a.PassportNumber != nil).
	const base = `
		UPDATE applicants SET
			first_name = $3, middle_name = $4, last_name = $5, date_of_birth = $6,
			gender = $7::gender, nationality = $8, passport_expiry_date = $9,
			passport_issuing_country = $10, phone = $11, email = $12, address = $13::jsonb`
	const where = `
		WHERE id = $1::uuid AND account_id = $2::uuid AND deleted_at IS NULL
		RETURNING updated_at`

	args := []any{
		a.ID.String(), a.AccountID.String(), a.FirstName, a.MiddleName, a.LastName, a.DateOfBirth,
		string(a.Gender), a.Nationality, a.PassportExpiryDate, a.PassportIssuingCountry,
		a.Phone, a.Email, addr,
	}

	q := base + where
	if a.PassportNumber != nil {
		enc, hash, last4, err := r.encryptPassport(a)
		if err != nil {
			return err
		}
		q = base + `,
			passport_number_enc = $14, passport_number_hash = $15, passport_number_last4 = $16` + where
		args = append(args, enc, hash, last4)
		a.PassportNumberLast4 = last4
	}

	err = r.pool.QueryRow(ctx, q, args...).Scan(&a.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return mapWriteErr(err)
	}
	return nil
}

func (r *ApplicantRepo) SoftDelete(ctx context.Context, accountID, id uuid.UUID, deletedAt time.Time) error {
	const q = `
		UPDATE applicants SET deleted_at = $3
		WHERE id = $1::uuid AND account_id = $2::uuid AND deleted_at IS NULL
		RETURNING id::text`
	var idStr string
	err := r.pool.QueryRow(ctx, q, id.String(), accountID.String(), deletedAt).Scan(&idStr)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return err
	}
	return nil
}

// encryptPassport returns the ciphertext, blind index and last4 for the
// applicant's passport number, or all-nil when no number is set.
func (r *ApplicantRepo) encryptPassport(a *domain.Applicant) (enc, hash []byte, last4 *string, err error) {
	if a.PassportNumber == nil {
		return nil, nil, nil, nil
	}
	norm := normalizePassport(*a.PassportNumber)
	if norm == "" {
		return nil, nil, nil, nil
	}
	enc, err = r.cipher.Encrypt([]byte(norm))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encrypt passport: %w", err)
	}
	hash = r.cipher.BlindIndex([]byte(norm))
	l4 := norm
	if len(l4) > 4 {
		l4 = l4[len(l4)-4:]
	}
	last4 = &l4
	return enc, hash, last4, nil
}

// normalizePassport upper-cases and trims so equivalent numbers encrypt to the
// same blind index.
func normalizePassport(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

func scanApplicant(row pgx.Row) (*domain.Applicant, error) {
	var (
		a       domain.Applicant
		idStr   string
		acctStr string
		gender  string
		addrRaw []byte
	)
	err := row.Scan(
		&idStr, &acctStr, &a.FirstName, &a.MiddleName, &a.LastName,
		&a.DateOfBirth, &gender, &a.Nationality,
		&a.PassportNumberLast4, &a.PassportExpiryDate, &a.PassportIssuingCountry,
		&a.Phone, &a.Email, &addrRaw, &a.CreatedAt, &a.UpdatedAt, &a.DeletedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse applicant id: %w", err)
	}
	a.ID = id
	accountID, err := uuid.Parse(acctStr)
	if err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	a.AccountID = accountID
	a.Gender = domain.Gender(gender)

	if len(addrRaw) > 0 {
		if err := json.Unmarshal(addrRaw, &a.Address); err != nil {
			return nil, fmt.Errorf("decode applicant address: %w", err)
		}
	}
	return &a, nil
}
