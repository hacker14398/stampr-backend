package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// PricingRepo is a Postgres-backed repo.PricingRepo.
type PricingRepo struct {
	pool *pgxpool.Pool
}

var _ repo.PricingRepo = (*PricingRepo)(nil)

// NewPricingRepo returns a Postgres-backed pricing repository.
func NewPricingRepo(pool *pgxpool.Pool) *PricingRepo {
	return &PricingRepo{pool: pool}
}

const pricingColumns = `
	id::text, visa_type_id::text, processing_speed, validity_label, entry_type,
	applicant_age_band, service_fee_paise, embassy_fee_paise,
	min_applicants_for_group_discount, group_discount_percent, is_active,
	created_at, updated_at`

func (r *PricingRepo) ListByVisaType(ctx context.Context, visaTypeID uuid.UUID) ([]*domain.PricingEntry, error) {
	q := `SELECT ` + pricingColumns + `
		FROM pricing_matrix
		WHERE visa_type_id = $1::uuid AND is_active
		ORDER BY processing_speed, applicant_age_band, validity_label NULLS FIRST, entry_type NULLS FIRST`
	rows, err := r.pool.Query(ctx, q, visaTypeID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.PricingEntry
	for rows.Next() {
		pe, err := scanPricing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pe)
	}
	return out, rows.Err()
}

func scanPricing(row pgx.Row) (*domain.PricingEntry, error) {
	var (
		pe      domain.PricingEntry
		idStr   string
		vtStr   string
		speed   string
		entry   *string
		ageBand string
	)
	err := row.Scan(&idStr, &vtStr, &speed, &pe.ValidityLabel, &entry, &ageBand,
		&pe.ServiceFeePaise, &pe.EmbassyFeePaise,
		&pe.MinApplicantsForGroupDiscount, &pe.GroupDiscountPercent, &pe.IsActive,
		&pe.CreatedAt, &pe.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}

	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, fmt.Errorf("parse pricing id: %w", err)
	}
	pe.ID = id
	vtID, err := uuid.Parse(vtStr)
	if err != nil {
		return nil, fmt.Errorf("parse visa_type id: %w", err)
	}
	pe.VisaTypeID = vtID
	pe.ProcessingSpeed = domain.ProcessingSpeed(speed)
	pe.AgeBand = domain.AgeBand(ageBand)
	if entry != nil {
		et := domain.EntryType(*entry)
		pe.EntryType = &et
	}
	return &pe, nil
}
