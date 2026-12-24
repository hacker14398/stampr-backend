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

// ConsentRepo is a Postgres-backed repo.ConsentRepo.
type ConsentRepo struct {
	pool *pgxpool.Pool
}

var _ repo.ConsentRepo = (*ConsentRepo)(nil)

// NewConsentRepo returns a Postgres-backed consent repository.
func NewConsentRepo(pool *pgxpool.Pool) *ConsentRepo {
	return &ConsentRepo{pool: pool}
}

const consentColumns = `
	id::text, account_id::text, consent_type, consent_version,
	granted_at, revoked_at, text_snapshot, ip_address::text, user_agent`

func (r *ConsentRepo) Create(ctx context.Context, c *domain.Consent) error {
	return insertConsent(ctx, r.pool, c)
}

// insertConsent inserts one consent row through q (the pool or a signup tx).
func insertConsent(ctx context.Context, q rowQuerier, c *domain.Consent) error {
	const stmt = `
		INSERT INTO consents (
			account_id, consent_type, consent_version, text_snapshot,
			ip_address, user_agent
		) VALUES ($1::uuid, $2::consent_type, $3, $4, $5::inet, $6)
		RETURNING id::text, granted_at`

	var idStr string
	err := q.QueryRow(ctx, stmt,
		c.AccountID.String(),
		string(c.ConsentType),
		c.ConsentVersion,
		c.TextSnapshot,
		c.IPAddress,
		c.UserAgent,
	).Scan(&idStr, &c.GrantedAt)
	if err != nil {
		return err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse consent id: %w", err)
	}
	c.ID = id
	return nil
}

func (r *ConsentRepo) ListByAccount(ctx context.Context, accountID uuid.UUID) ([]domain.Consent, error) {
	q := `SELECT ` + consentColumns + `
		FROM consents
		WHERE account_id = $1::uuid
		ORDER BY granted_at DESC`

	rows, err := r.pool.Query(ctx, q, accountID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Consent
	for rows.Next() {
		c, err := scanConsent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *ConsentRepo) Revoke(ctx context.Context, id uuid.UUID, revokedAt time.Time) error {
	const q = `
		UPDATE consents
		SET revoked_at = $2
		WHERE id = $1::uuid AND revoked_at IS NULL
		RETURNING id::text`

	var idStr string
	err := r.pool.QueryRow(ctx, q, id.String(), revokedAt).Scan(&idStr)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return err
	}
	return nil
}

func scanConsent(row pgx.Row) (*domain.Consent, error) {
	var (
		c           domain.Consent
		idStr       string
		accountStr  string
		consentType string
	)
	err := row.Scan(
		&idStr, &accountStr, &consentType, &c.ConsentVersion,
		&c.GrantedAt, &c.RevokedAt, &c.TextSnapshot, &c.IPAddress, &c.UserAgent,
	)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse consent id: %w", err)
	}
	accountID, err := uuid.Parse(accountStr)
	if err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}

	c.ID = id
	c.AccountID = accountID
	c.ConsentType = domain.ConsentType(consentType)
	return &c, nil
}
