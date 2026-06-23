package wiring

import (
	"github.com/jackc/pgx/v5/pgxpool"

	mehandler "github.com/itachi47/stampr-backend/internal/http/handlers/me"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

// MeHandler wires the /api/v1/me routes and their dependencies.
func MeHandler(pool *pgxpool.Pool) *mehandler.Handler {
	return mehandler.NewHandler(postgres.NewAccountRepo(pool))
}
