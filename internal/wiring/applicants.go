package wiring

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/applicant"
	"github.com/hacker14398/stampr-backend/internal/config"
	applicantshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/applicants"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// ApplicantsHandler wires the /api/v1/me/applicants routes and their dependencies.
func ApplicantsHandler(cfg *config.Config, pool *pgxpool.Pool) (*applicantshandler.Handler, error) {
	cipher, err := FieldCipher(cfg)
	if err != nil {
		return nil, err
	}
	repo := postgres.NewApplicantRepo(pool, cipher)
	svc := applicant.NewService(repo)
	return applicantshandler.NewHandler(svc), nil
}
