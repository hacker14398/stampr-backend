package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// VisaTypeRepo is a Postgres-backed repo.VisaTypeRepo.
type VisaTypeRepo struct {
	pool *pgxpool.Pool
}

var _ repo.VisaTypeRepo = (*VisaTypeRepo)(nil)

// NewVisaTypeRepo returns a Postgres-backed visa-type repository.
func NewVisaTypeRepo(pool *pgxpool.Pool) *VisaTypeRepo {
	return &VisaTypeRepo{pool: pool}
}

const visaTypeColumns = `
	id::text, country_code, code, display_name, description, requirements_markdown,
	default_processing_days, is_active, created_at, updated_at`

func (r *VisaTypeRepo) ListByCountry(ctx context.Context, countryCode string) ([]*domain.VisaType, error) {
	q := `SELECT ` + visaTypeColumns + `
		FROM visa_types
		WHERE country_code = $1 AND is_active
		ORDER BY code`
	rows, err := r.pool.Query(ctx, q, countryCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.VisaType
	for rows.Next() {
		vt, err := scanVisaType(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, vt)
	}
	return out, rows.Err()
}

func (r *VisaTypeRepo) GetByCountryAndCode(ctx context.Context, countryCode, code string) (*domain.VisaType, error) {
	q := `SELECT ` + visaTypeColumns + `
		FROM visa_types
		WHERE country_code = $1 AND code = $2 AND is_active`
	return scanVisaType(r.pool.QueryRow(ctx, q, countryCode, code))
}

func (r *VisaTypeRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.VisaType, error) {
	q := `SELECT ` + visaTypeColumns + `
		FROM visa_types
		WHERE id = $1::uuid AND is_active`
	return scanVisaType(r.pool.QueryRow(ctx, q, id.String()))
}

func scanVisaType(row pgx.Row) (*domain.VisaType, error) {
	var (
		vt    domain.VisaType
		idStr string
	)
	err := row.Scan(&idStr, &vt.CountryCode, &vt.Code, &vt.DisplayName, &vt.Description,
		&vt.RequirementsMarkdown, &vt.DefaultProcessingDays, &vt.IsActive, &vt.CreatedAt, &vt.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse visa_type id: %w", err)
	}
	vt.ID = id
	vt.CountryCode = strings.TrimSpace(vt.CountryCode)
	return &vt, nil
}
