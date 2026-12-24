package wiring

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/email"
	mehandler "github.com/hacker14398/stampr-backend/internal/http/handlers/me"
	"github.com/hacker14398/stampr-backend/internal/profile"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// MeHandler wires the /api/v1/me routes and their dependencies.
func MeHandler(cfg *config.Config, log *slog.Logger, pool *pgxpool.Pool) (*mehandler.Handler, error) {
	mailer, err := EmailProvider(cfg, log)
	if err != nil {
		return nil, err
	}

	accounts := postgres.NewAccountRepo(pool)
	verifyTokens := postgres.NewEmailVerificationTokenRepo(pool)
	profileSvc := profile.NewService(accounts, verifyTokens, mailer, email.Address(cfg.EmailFrom), WebLinks(cfg))

	return mehandler.NewHandler(accounts, profileSvc), nil
}
