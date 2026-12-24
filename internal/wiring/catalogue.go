package wiring

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/config"
	cataloguehandler "github.com/hacker14398/stampr-backend/internal/http/handlers/catalogue"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// CatalogueHandler wires the public /api/v1/destinations routes and their
// dependencies. No auth or field encryption is involved — this is read-only
// reference data plus the quote computation.
func CatalogueHandler(cfg *config.Config, pool *pgxpool.Pool) (*cataloguehandler.Handler, error) {
	svc := catalogue.NewService(
		postgres.NewDestinationRepo(pool),
		postgres.NewVisaTypeRepo(pool),
		postgres.NewPricingRepo(pool),
		cfg.QuoteTTL,
	)
	return cataloguehandler.NewHandler(svc), nil
}
