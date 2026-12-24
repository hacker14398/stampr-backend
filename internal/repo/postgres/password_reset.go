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

// PasswordResetTokenRepo is a Postgres-backed repo.PasswordResetTokenRepo.
type PasswordResetTokenRepo struct {
	pool *pgxpool.Pool
}

var _ repo.PasswordResetTokenRepo = (*PasswordResetTokenRepo)(nil)

// NewPasswordResetTokenRepo returns a Postgres-backed reset-token repository.
func NewPasswordResetTokenRepo(pool *pgxpool.Pool) *PasswordResetTokenRepo {
	return &PasswordResetTokenRepo{pool: pool}
}

// #nosec G101 -- SQL column list, not a credential
const passwordResetTokenColumns = `
	id::text, account_id::text, token_hash, expires_at, consumed_at, created_at`

func (r *PasswordResetTokenRepo) Create(ctx context.Context, t *domain.PasswordResetToken) error {
	const q = `
		INSERT INTO password_reset_tokens (account_id, token_hash, expires_at)
		VALUES ($1::uuid, $2, $3)
		RETURNING id::text, created_at`

	var idStr string
	err := r.pool.QueryRow(ctx, q, t.AccountID.String(), t.TokenHash, t.ExpiresAt).
		Scan(&idStr, &t.CreatedAt)
	if err != nil {
		return mapWriteErr(err)
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse reset token id: %w", err)
	}
	t.ID = id
	return nil
}

func (r *PasswordResetTokenRepo) GetActiveByHash(ctx context.Context, tokenHash string) (*domain.PasswordResetToken, error) {
	q := `SELECT ` + passwordResetTokenColumns + `
		FROM password_reset_tokens
		WHERE token_hash = $1
		  AND consumed_at IS NULL
		  AND expires_at > now()
		LIMIT 1`
	return scanPasswordResetToken(r.pool.QueryRow(ctx, q, tokenHash))
}

func (r *PasswordResetTokenRepo) Consume(ctx context.Context, id uuid.UUID, consumedAt time.Time) error {
	const q = `
		UPDATE password_reset_tokens SET consumed_at = $2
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

func (r *PasswordResetTokenRepo) InvalidateForAccount(ctx context.Context, accountID uuid.UUID, consumedAt time.Time) error {
	const q = `
		UPDATE password_reset_tokens SET consumed_at = $2
		WHERE account_id = $1::uuid AND consumed_at IS NULL`
	_, err := r.pool.Exec(ctx, q, accountID.String(), consumedAt)
	return err
}

func scanPasswordResetToken(row pgx.Row) (*domain.PasswordResetToken, error) {
	var (
		t          domain.PasswordResetToken
		idStr      string
		accountStr string
	)
	err := row.Scan(&idStr, &accountStr, &t.TokenHash, &t.ExpiresAt, &t.ConsumedAt, &t.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse reset token id: %w", err)
	}
	t.ID = id
	accountID, err := uuid.Parse(accountStr)
	if err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	t.AccountID = accountID
	return &t, nil
}
