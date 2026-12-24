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

// OTPRepo is a Postgres-backed repo.OTPRepo.
type OTPRepo struct {
	pool *pgxpool.Pool
}

var _ repo.OTPRepo = (*OTPRepo)(nil)

// NewOTPRepo returns a Postgres-backed OTP repository.
func NewOTPRepo(pool *pgxpool.Pool) *OTPRepo {
	return &OTPRepo{pool: pool}
}

const otpColumns = `
	id::text, account_id::text, phone, purpose, code_hash,
	attempts, max_attempts, expires_at, consumed_at, created_at`

func (r *OTPRepo) Create(ctx context.Context, o *domain.OTPCode) error {
	if o.MaxAttempts == 0 {
		o.MaxAttempts = 5
	}
	var accountID *string
	if o.AccountID != nil {
		s := o.AccountID.String()
		accountID = &s
	}

	const q = `
		INSERT INTO otp_codes (
			account_id, phone, purpose, code_hash, max_attempts, expires_at
		) VALUES ($1::uuid, $2, $3, $4, $5, $6)
		RETURNING id::text, created_at`

	var idStr string
	err := r.pool.QueryRow(ctx, q,
		accountID, o.Phone, string(o.Purpose), o.CodeHash, o.MaxAttempts, o.ExpiresAt,
	).Scan(&idStr, &o.CreatedAt)
	if err != nil {
		return err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse otp id: %w", err)
	}
	o.ID = id
	return nil
}

func (r *OTPRepo) GetActive(ctx context.Context, phone string, purpose domain.OTPPurpose) (*domain.OTPCode, error) {
	q := `SELECT ` + otpColumns + `
		FROM otp_codes
		WHERE phone = $1 AND purpose = $2
		  AND consumed_at IS NULL
		  AND expires_at > now()
		  AND attempts < max_attempts
		ORDER BY created_at DESC
		LIMIT 1`
	return scanOTP(r.pool.QueryRow(ctx, q, phone, string(purpose)))
}

func (r *OTPRepo) Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error {
	const q = `
		UPDATE otp_codes SET consumed_at = $2
		WHERE id = $1::uuid AND consumed_at IS NULL
		RETURNING id::text`
	var idStr string
	err := r.pool.QueryRow(ctx, q, id.String(), consumedAt).Scan(&idStr)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return err
	}
	return nil
}

// ClaimAttempt increments attempts on the newest active OTP before the caller
// compares the code. FOR UPDATE serialises concurrent claims on the same row,
// and the outer predicate re-checks attempts < max_attempts against the locked
// row version, so at most max_attempts claims can ever succeed (M2).
func (r *OTPRepo) ClaimAttempt(ctx context.Context, phone string, purpose domain.OTPPurpose) (*domain.OTPCode, error) {
	q := `UPDATE otp_codes SET attempts = attempts + 1
		WHERE id = (
			SELECT id FROM otp_codes
			WHERE phone = $1 AND purpose = $2
			  AND consumed_at IS NULL
			  AND expires_at > now()
			  AND attempts < max_attempts
			ORDER BY created_at DESC
			LIMIT 1
			FOR UPDATE
		)
		  AND consumed_at IS NULL
		  AND attempts < max_attempts
		RETURNING ` + otpColumns
	return scanOTP(r.pool.QueryRow(ctx, q, phone, string(purpose)))
}

func (r *OTPRepo) InvalidateActive(ctx context.Context, phone string, purpose domain.OTPPurpose, consumedAt time.Time) error {
	const q = `
		UPDATE otp_codes SET consumed_at = $3
		WHERE phone = $1 AND purpose = $2
		  AND consumed_at IS NULL
		  AND expires_at > now()`
	_, err := r.pool.Exec(ctx, q, phone, string(purpose), consumedAt)
	return err
}

func scanOTP(row pgx.Row) (*domain.OTPCode, error) {
	var (
		o          domain.OTPCode
		idStr      string
		accountStr *string
		purpose    string
	)
	err := row.Scan(
		&idStr, &accountStr, &o.Phone, &purpose, &o.CodeHash,
		&o.Attempts, &o.MaxAttempts, &o.ExpiresAt, &o.ConsumedAt, &o.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse otp id: %w", err)
	}
	o.ID = id
	o.Purpose = domain.OTPPurpose(purpose)
	if accountStr != nil {
		aid, err := uuid.Parse(*accountStr)
		if err != nil {
			return nil, fmt.Errorf("parse account id: %w", err)
		}
		o.AccountID = &aid
	}
	return &o, nil
}
