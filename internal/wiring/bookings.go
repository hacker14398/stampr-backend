package wiring

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hacker14398/stampr-backend/internal/booking"
	"github.com/hacker14398/stampr-backend/internal/catalogue"
	"github.com/hacker14398/stampr-backend/internal/config"
	bookingshandler "github.com/hacker14398/stampr-backend/internal/http/handlers/bookings"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// BookingsHandler wires the /api/v1/bookings and /api/v1/applications routes.
// The booking service reuses the catalogue pricing engine to lock fees and the
// applicant repo (needs the field cipher) to verify ownership.
func BookingsHandler(cfg *config.Config, pool *pgxpool.Pool) (*bookingshandler.Handler, error) {
	cipher, err := FieldCipher(cfg)
	if err != nil {
		return nil, err
	}
	visaTypes := postgres.NewVisaTypeRepo(pool)
	pricer := catalogue.NewService(
		postgres.NewDestinationRepo(pool),
		visaTypes,
		postgres.NewPricingRepo(pool),
		cfg.QuoteTTL,
	)
	svc := booking.NewService(
		postgres.NewBookingRepo(pool),
		postgres.NewApplicantRepo(pool, cipher),
		visaTypes,
		pricer,
	)
	return bookingshandler.NewHandler(svc), nil
}
