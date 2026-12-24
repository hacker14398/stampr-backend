// Package postgres holds pgx-backed implementations of the repo contracts.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// AccountRepo is a Postgres-backed repo.AccountRepo.
type AccountRepo struct {
	pool *pgxpool.Pool
}

// compile-time checks that *AccountRepo satisfies the contracts.
var (
	_ repo.AccountRepo = (*AccountRepo)(nil)
	_ repo.SignupRepo  = (*AccountRepo)(nil)
)

// NewAccountRepo returns a Postgres-backed account repository.
func NewAccountRepo(pool *pgxpool.Pool) *AccountRepo {
	return &AccountRepo{pool: pool}
}

// accountColumns is the SELECT list used by all reads, in scanAccount's order.
// UUID and citext columns are cast to text so they scan into plain Go strings
// without any pgx type registration.
const accountColumns = `
	id::text, account_type, email::text, phone, password_hash,
	email_verified_at, phone_verified_at, status, full_name,
	business_legal_name, business_gstin, business_pan, business_address,
	last_login_at, created_at, updated_at`

func (r *AccountRepo) Create(ctx context.Context, a *domain.Account) error {
	return insertAccount(ctx, r.pool, a)
}

// rowQuerier is the subset of pgx shared by *pgxpool.Pool and pgx.Tx that the
// account and consent insert helpers need. (Named apart from booking.go's
// querier so the two files can evolve independently.)
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func insertAccount(ctx context.Context, q rowQuerier, a *domain.Account) error {
	if a.Status == "" {
		a.Status = domain.AccountStatusActive
	}
	addr, err := marshalAddress(a.BusinessAddress)
	if err != nil {
		return err
	}

	const stmt = `
		INSERT INTO accounts (
			account_type, email, phone, password_hash, status,
			business_legal_name, business_gstin, business_pan, business_address,
			full_name
		) VALUES ($1::account_type, $2, $3, $4, $5::account_status, $6, $7, $8, $9::jsonb, $10)
		RETURNING id::text, created_at, updated_at`

	var idStr string
	err = q.QueryRow(ctx, stmt,
		string(a.AccountType), a.Email, a.Phone, a.PasswordHash, string(a.Status),
		a.BusinessLegalName, a.BusinessGSTIN, a.BusinessPAN, addr,
		a.FullName,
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

// TouchLastLogin stamps last_login_at and nothing else (H3).
func (r *AccountRepo) TouchLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	return r.execOne(ctx, `UPDATE accounts SET last_login_at = $2 WHERE id = $1::uuid`, id.String(), at)
}

// UpdatePassword replaces password_hash and nothing else.
func (r *AccountRepo) UpdatePassword(ctx context.Context, id uuid.UUID, passwordHash string) error {
	return r.execOne(ctx, `UPDATE accounts SET password_hash = $2 WHERE id = $1::uuid`, id.String(), passwordHash)
}

// MarkPhoneVerified sets phone_verified_at once (an existing stamp is kept) and
// returns the stored account.
func (r *AccountRepo) MarkPhoneVerified(ctx context.Context, id uuid.UUID, at time.Time) (*domain.Account, error) {
	q := `UPDATE accounts SET phone_verified_at = COALESCE(phone_verified_at, $2)
		WHERE id = $1::uuid
		RETURNING ` + accountColumns
	return scanAccount(r.pool.QueryRow(ctx, q, id.String(), at))
}

// UpdateEmail switches the email and stamps email_verified_at.
func (r *AccountRepo) UpdateEmail(ctx context.Context, id uuid.UUID, email string, verifiedAt time.Time) error {
	return r.execOne(ctx, `UPDATE accounts SET email = $2, email_verified_at = $3 WHERE id = $1::uuid`,
		id.String(), email, verifiedAt)
}

// UpdateBusinessAddress replaces business_address (an empty map clears it).
func (r *AccountRepo) UpdateBusinessAddress(ctx context.Context, id uuid.UUID, addr map[string]any) error {
	raw, err := marshalAddress(addr)
	if err != nil {
		return err
	}
	return r.execOne(ctx, `UPDATE accounts SET business_address = $2::jsonb WHERE id = $1::uuid`, id.String(), raw)
}

// UpdateFullName replaces full_name (nil clears it) and nothing else.
func (r *AccountRepo) UpdateFullName(ctx context.Context, id uuid.UUID, fullName *string) error {
	return r.execOne(ctx, `UPDATE accounts SET full_name = $2 WHERE id = $1::uuid`, id.String(), fullName)
}

// execOne runs a single-row UPDATE and maps "no row" to ErrNotFound and a
// unique violation to ErrConflict.
func (r *AccountRepo) execOne(ctx context.Context, q string, args ...any) error {
	tag, err := r.pool.Exec(ctx, q, args...)
	if err != nil {
		return mapWriteErr(err)
	}
	if tag.RowsAffected() == 0 {
		return repo.ErrNotFound
	}
	return nil
}

// CreateAccountWithConsents implements repo.SignupRepo: superseded unverified
// accounts are removed, then the account and its consents are inserted, all in
// one transaction. A failure at any step leaves nothing behind (H5).
func (r *AccountRepo) CreateAccountWithConsents(ctx context.Context, a *domain.Account, consents []domain.Consent, supersede []uuid.UUID) (err error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if len(supersede) > 0 {
		ids := make([]string, len(supersede))
		for i, id := range supersede {
			ids[i] = id.String()
		}
		// Guarded delete: only rows that are still active and unverified go. If
		// one was verified since the caller looked, the signup must not win.
		tag, delErr := tx.Exec(ctx, `
			DELETE FROM accounts
			WHERE id = ANY($1::uuid[])
			  AND phone_verified_at IS NULL
			  AND status = 'active'`, ids)
		if delErr != nil {
			return delErr
		}
		if tag.RowsAffected() != int64(len(supersede)) {
			return repo.ErrConflict
		}
	}

	if err = insertAccount(ctx, tx, a); err != nil {
		return err
	}
	for i := range consents {
		consents[i].AccountID = a.ID
		if err = insertConsent(ctx, tx, &consents[i]); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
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
		&a.EmailVerifiedAt, &a.PhoneVerifiedAt, &status, &a.FullName,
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
