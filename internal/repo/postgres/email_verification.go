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

// EmailVerificationTokenRepo is a Postgres-backed repo.EmailVerificationTokenRepo.
type EmailVerificationTokenRepo struct {
	pool *pgxpool.Pool
}

var _ repo.EmailVerificationTokenRepo = (*EmailVerificationTokenRepo)(nil)

// NewEmailVerificationTokenRepo returns a Postgres-backed email-change token repository.
func NewEmailVerificationTokenRepo(pool *pgxpool.Pool) *EmailVerificationTokenRepo {
	return &EmailVerificationTokenRepo{pool: pool}
}

// #nosec G101 -- SQL column list, not a credential
const emailVerificationTokenColumns = `
	id::text, account_id::text, new_email::text, token_hash, expires_at, consumed_at, created_at`

func (r *EmailVerificationTokenRepo) Create(ctx context.Context, t *domain.EmailVerificationToken) error {
	const q = `
		INSERT INTO email_verification_tokens (account_id, new_email, token_hash, expires_at)
		VALUES ($1::uuid, $2, $3, $4)
		RETURNING id::text, created_at`

	var idStr string
	err := r.pool.QueryRow(ctx, q, t.AccountID.String(), t.NewEmail, t.TokenHash, t.ExpiresAt).
		Scan(&idStr, &t.CreatedAt)
	if err != nil {
		return mapWriteErr(err)
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse email verification token id: %w", err)
	}
	t.ID = id
	return nil
}

func (r *EmailVerificationTokenRepo) GetActiveByHash(ctx context.Context, tokenHash string) (*domain.EmailVerificationToken, error) {
	q := `SELECT ` + emailVerificationTokenColumns + `
		FROM email_verification_tokens
		WHERE token_hash = $1
		  AND consumed_at IS NULL
		  AND expires_at > now()
		LIMIT 1`
	return scanEmailVerificationToken(r.pool.QueryRow(ctx, q, tokenHash))
}

func (r *EmailVerificationTokenRepo) GetActiveForAccount(ctx context.Context, accountID uuid.UUID) (*domain.EmailVerificationToken, error) {
	// Uses the partial index on account_id WHERE consumed_at IS NULL. A new
	// change request consumes older tokens, so at most one row normally matches;
	// the ORDER BY makes the newest win regardless.
	q := `SELECT ` + emailVerificationTokenColumns + `
		FROM email_verification_tokens
		WHERE account_id = $1::uuid
		  AND consumed_at IS NULL
		  AND expires_at > now()
		ORDER BY created_at DESC
		LIMIT 1`
	return scanEmailVerificationToken(r.pool.QueryRow(ctx, q, accountID.String()))
}

func (r *EmailVerificationTokenRepo) Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error {
	const q = `
		UPDATE email_verification_tokens SET consumed_at = $2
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

func (r *EmailVerificationTokenRepo) InvalidateForAccount(ctx context.Context, accountID uuid.UUID, consumedAt time.Time) error {
	const q = `
		UPDATE email_verification_tokens SET consumed_at = $2
		WHERE account_id = $1::uuid AND consumed_at IS NULL`
	_, err := r.pool.Exec(ctx, q, accountID.String(), consumedAt)
	return err
}

func scanEmailVerificationToken(row pgx.Row) (*domain.EmailVerificationToken, error) {
	var (
		t          domain.EmailVerificationToken
		idStr      string
		accountStr string
	)
	err := row.Scan(&idStr, &accountStr, &t.NewEmail, &t.TokenHash, &t.ExpiresAt, &t.ConsumedAt, &t.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse email verification token id: %w", err)
	}
	t.ID = id
	accountID, err := uuid.Parse(accountStr)
	if err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	t.AccountID = accountID
	return &t, nil
}
