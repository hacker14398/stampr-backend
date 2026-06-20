// Package postgres holds pgx-backed implementations of the repo contracts.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/repo"
)

// AccountRepo is a Postgres-backed repo.AccountRepo.
type AccountRepo struct {
	pool *pgxpool.Pool
}

// compile-time check that *AccountRepo satisfies the contract.
var _ repo.AccountRepo = (*AccountRepo)(nil)

// NewAccountRepo returns a Postgres-backed account repository.
func NewAccountRepo(pool *pgxpool.Pool) *AccountRepo {
	return &AccountRepo{pool: pool}
}

// accountColumns is the SELECT list used by all reads, in scanAccount's order.
// UUID and citext columns are cast to text so they scan into plain Go strings
// without any pgx type registration.
const accountColumns = `
	id::text, account_type, email::text, phone, password_hash,
	email_verified_at, phone_verified_at, status,
	business_legal_name, business_gstin, business_pan, business_address,
	last_login_at, created_at, updated_at`

func (r *AccountRepo) Create(ctx context.Context, a *domain.Account) error {
	if a.Status == "" {
		a.Status = domain.AccountStatusActive
	}
	addr, err := marshalAddress(a.BusinessAddress)
	if err != nil {
		return err
	}

	const q = `
		INSERT INTO accounts (
			account_type, email, phone, password_hash, status,
			business_legal_name, business_gstin, business_pan, business_address
		) VALUES ($1::account_type, $2, $3, $4, $5::account_status, $6, $7, $8, $9::jsonb)
		RETURNING id::text, created_at, updated_at`

	var idStr string
	err = r.pool.QueryRow(ctx, q,
		string(a.AccountType), a.Email, a.Phone, a.PasswordHash, string(a.Status),
		a.BusinessLegalName, a.BusinessGSTIN, a.BusinessPAN, addr,
	).Scan(&idStr, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return mapWriteErr(err)
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return fmt.Errorf("parse account id: %w", err)
	}
	a.ID = id
	return nil
}

func (r *AccountRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Account, error) {
	q := `SELECT ` + accountColumns + ` FROM accounts WHERE id = $1::uuid`
	return scanAccount(r.pool.QueryRow(ctx, q, id.String()))
}

func (r *AccountRepo) GetByEmail(ctx context.Context, email string) (*domain.Account, error) {
	q := `SELECT ` + accountColumns + ` FROM accounts WHERE email = $1`
	return scanAccount(r.pool.QueryRow(ctx, q, email))
}

func (r *AccountRepo) GetByPhone(ctx context.Context, phone string) (*domain.Account, error) {
	q := `SELECT ` + accountColumns + ` FROM accounts WHERE phone = $1`
	return scanAccount(r.pool.QueryRow(ctx, q, phone))
}

func (r *AccountRepo) Update(ctx context.Context, a *domain.Account) error {
	addr, err := marshalAddress(a.BusinessAddress)
	if err != nil {
		return err
	}

	const q = `
		UPDATE accounts SET
			email = $2, phone = $3, password_hash = $4, status = $5::account_status,
			email_verified_at = $6, phone_verified_at = $7,
			business_legal_name = $8, business_gstin = $9, business_pan = $10,
			business_address = $11::jsonb, last_login_at = $12
		WHERE id = $1::uuid
		RETURNING updated_at`

	err = r.pool.QueryRow(ctx, q,
		a.ID.String(), a.Email, a.Phone, a.PasswordHash, string(a.Status),
		a.EmailVerifiedAt, a.PhoneVerifiedAt,
		a.BusinessLegalName, a.BusinessGSTIN, a.BusinessPAN, addr, a.LastLoginAt,
	).Scan(&a.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.ErrNotFound
		}
		return mapWriteErr(err)
	}
	return nil
}

// scanAccount reads one row in accountColumns order into a domain.Account.
func scanAccount(row pgx.Row) (*domain.Account, error) {
	var (
		a        domain.Account
		idStr    string
		acctType string
		status   string
		addrRaw  []byte
	)
	err := row.Scan(
		&idStr, &acctType, &a.Email, &a.Phone, &a.PasswordHash,
		&a.EmailVerifiedAt, &a.PhoneVerifiedAt, &status,
		&a.BusinessLegalName, &a.BusinessGSTIN, &a.BusinessPAN, &addrRaw,
		&a.LastLoginAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse account id: %w", err)
	}
	a.ID = id
	a.AccountType = domain.AccountType(acctType)
	a.Status = domain.AccountStatus(status)

	if len(addrRaw) > 0 {
		if err := json.Unmarshal(addrRaw, &a.BusinessAddress); err != nil {
			return nil, fmt.Errorf("decode business_address: %w", err)
		}
	}
	return &a, nil
}

// marshalAddress returns a *string of JSON (or nil for an empty map) suitable
// for binding to a $n::jsonb parameter.
func marshalAddress(m map[string]any) (*string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode business_address: %w", err)
	}
	s := string(b)
	return &s, nil
}

// mapWriteErr converts a Postgres unique-violation into repo.ErrConflict and
// passes everything else through unchanged.
func mapWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return repo.ErrConflict
	}
	return err
}
