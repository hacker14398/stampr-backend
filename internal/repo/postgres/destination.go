package postgres

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/repo"
)

// nullRank is the effective popularity_rank used for unranked destinations so
// they sort last but still paginate deterministically alongside ranked ones.
const (
	nullRank    = 2147483647
	nullRankStr = "2147483647"
)

// DestinationRepo is a Postgres-backed repo.DestinationRepo.
type DestinationRepo struct {
	pool *pgxpool.Pool
}

var _ repo.DestinationRepo = (*DestinationRepo)(nil)

// NewDestinationRepo returns a Postgres-backed destination repository.
func NewDestinationRepo(pool *pgxpool.Pool) *DestinationRepo {
	return &DestinationRepo{pool: pool}
}

const destinationColumns = `country_code, display_name, image_url, description, is_active, popularity_rank, created_at, updated_at`

// listAggregates are the derived per-destination fields for the browse view:
// the number of active visa types and the cheapest configured total fee.
const listAggregates = `
	(SELECT count(*) FROM visa_types vt
	   WHERE vt.country_code = d.country_code AND vt.is_active) AS visa_types_count,
	(SELECT min(pm.service_fee_paise + pm.embassy_fee_paise)
	   FROM pricing_matrix pm
	   JOIN visa_types vt2 ON vt2.id = pm.visa_type_id
	   WHERE vt2.country_code = d.country_code AND vt2.is_active AND pm.is_active) AS starting_price_paise`

func (r *DestinationRepo) List(ctx context.Context, p repo.DestinationListParams) ([]*domain.DestinationListItem, string, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	where := []string{"d.is_active"}
	args := []any{}
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}

	if s := strings.TrimSpace(p.Search); s != "" {
		add("(d.display_name ILIKE '%%' || $%d || '%%' OR d.country_code ILIKE $%[1]d || '%%')", s)
	}
	if p.PopularOnly {
		where = append(where, "d.popularity_rank IS NOT NULL")
	}
	if p.Cursor != "" {
		rank, cc, err := decodeDestinationCursor(p.Cursor)
		if err != nil {
			return nil, "", err
		}
		// Row-value keyset: everything ordered after (rank, country_code).
		args = append(args, rank, cc)
		where = append(where, fmt.Sprintf("(COALESCE(d.popularity_rank, %d), d.country_code) > ($%d, $%d)", nullRank, len(args)-1, len(args)))
	}

	// Fetch one extra row to detect whether another page exists.
	args = append(args, limit+1)
	q := `SELECT ` + destinationColumns + `,` + listAggregates + `
		FROM destinations d
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY COALESCE(d.popularity_rank, ` + nullRankStr + `), d.country_code
		LIMIT $` + strconv.Itoa(len(args))

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var out []*domain.DestinationListItem
	for rows.Next() {
		var it domain.DestinationListItem
		if err := rows.Scan(
			&it.CountryCode, &it.DisplayName, &it.ImageURL, &it.Description,
			&it.IsActive, &it.PopularityRank, &it.CreatedAt, &it.UpdatedAt,
			&it.VisaTypesCount, &it.StartingPricePaise,
		); err != nil {
			return nil, "", err
		}
		it.CountryCode = strings.TrimSpace(it.CountryCode)
		out = append(out, &it)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	nextCursor := ""
	if len(out) > limit {
		last := out[limit-1]
		out = out[:limit]
		nextCursor = encodeDestinationCursor(last.PopularityRank, last.CountryCode)
	}
	return out, nextCursor, nil
}

func (r *DestinationRepo) Suggest(ctx context.Context, q string) ([]*domain.Destination, error) {
	const query = `SELECT ` + destinationColumns + `
		FROM destinations d
		WHERE d.is_active
		  AND (d.display_name ILIKE $1 || '%' OR d.country_code ILIKE $1 || '%')
		ORDER BY COALESCE(d.popularity_rank, ` + nullRankStr + `), d.display_name
		LIMIT 8`
	rows, err := r.pool.Query(ctx, query, strings.TrimSpace(q))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*domain.Destination
	for rows.Next() {
		d, err := scanDestination(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *DestinationRepo) GetByCode(ctx context.Context, countryCode string) (*domain.Destination, error) {
	const q = `SELECT ` + destinationColumns + `
		FROM destinations d
		WHERE d.country_code = $1 AND d.is_active`
	return scanDestination(r.pool.QueryRow(ctx, q, countryCode))
}

func scanDestination(row pgx.Row) (*domain.Destination, error) {
	var d domain.Destination
	err := row.Scan(&d.CountryCode, &d.DisplayName, &d.ImageURL, &d.Description,
		&d.IsActive, &d.PopularityRank, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repo.ErrNotFound
		}
		return nil, err
	}
	d.CountryCode = strings.TrimSpace(d.CountryCode)
	return &d, nil
}

// Cursor encodes the last row's ordering key (effective rank, country code) as
// an opaque base64 token.
func encodeDestinationCursor(rank *int, countryCode string) string {
	effective := nullRank
	if rank != nil {
		effective = *rank
	}
	raw := fmt.Sprintf("%d|%s", effective, countryCode)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeDestinationCursor(cursor string) (rank int, countryCode string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, "", repo.ErrInvalidCursor
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return 0, "", repo.ErrInvalidCursor
	}
	rank, err = strconv.Atoi(parts[0])
	if err != nil {
		return 0, "", repo.ErrInvalidCursor
	}
	return rank, parts[1], nil
}
