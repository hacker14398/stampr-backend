package wiring

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/itachi47/stampr-backend/internal/auth/login"
	"github.com/itachi47/stampr-backend/internal/auth/otp"
	"github.com/itachi47/stampr-backend/internal/auth/passwordchange"
	"github.com/itachi47/stampr-backend/internal/auth/passwordreset"
	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/auth/signup"
	"github.com/itachi47/stampr-backend/internal/config"
	"github.com/itachi47/stampr-backend/internal/email"
	authhandler "github.com/itachi47/stampr-backend/internal/http/handlers/auth"
	"github.com/itachi47/stampr-backend/internal/ratelimit"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

// AuthHandler wires auth HTTP routes and their dependencies.
func AuthHandler(cfg *config.Config, log *slog.Logger, pool *pgxpool.Pool, rdb *redis.Client, sessions *session.Store) (*authhandler.Handler, error) {
	sms, err := SMSProvider(cfg, log)
	if err != nil {
		return nil, err
	}
	mailer, err := EmailProvider(cfg, log)
	if err != nil {
		return nil, err
	}

	accounts := postgres.NewAccountRepo(pool)
	consents := postgres.NewConsentRepo(pool)
	otpRepo := postgres.NewOTPRepo(pool)
	resetTokens := postgres.NewPasswordResetTokenRepo(pool)
	otpSvc := otp.NewService(otpRepo, sms)
	signupSvc := signup.NewService(accounts, consents, otpSvc)

	loginLimiter := ratelimit.NewFailureLimiter(rdb, "ratelimit:login:fail:", login.MaxFailures, login.Window)
	loginSvc := login.NewService(accounts, loginLimiter)

	pwResetSvc := passwordreset.NewService(accounts, resetTokens, mailer, sessions, email.Address(cfg.EmailFrom))
	pwChangeSvc := passwordchange.NewService(accounts, otpSvc, sessions)

	return authhandler.NewHandler(signupSvc, loginSvc, otpSvc, pwResetSvc, pwChangeSvc, sessions), nil
}
