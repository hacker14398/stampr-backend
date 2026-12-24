package wiring

import (
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/async"
	"github.com/hacker14398/stampr-backend/internal/auth/login"
	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordchange"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordreset"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/auth/token"
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/email"
	authhandler "github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// Per-route limits (spec §9.7, H10). Login throttling lives in package login;
// OTP sends are capped per phone by the OTP send budget.
const (
	signupPerIPPerHour      = 3
	verifyOTPPerPhonePerHr  = 10
	resetRequestPerHour     = 3
	resetConfirmPer15Min    = 5
	tokenRefreshPerIPPerMin = 30
	rateLimitKeyPrefix      = "ratelimit:"
	otpSendBudgetKeyPrefix  = "ratelimit:otp-send:"
	loginPerIPKeyPrefix     = "ratelimit:login:fail:"
	loginPerEmailKeyPrefix  = "ratelimit:login:email:"
	rateLimitWindowHour     = time.Hour
	rateLimitWindow15Minute = 15 * time.Minute
	rateLimitWindowMinute   = time.Minute
)

// AuthLimits builds the per-route limiters, or no-op limiters when
// DISABLE_RATE_LIMITS=true (development only; config refuses it elsewhere).
func AuthLimits(cfg *config.Config, rdb redis.Scripter) authhandler.Limits {
	if cfg.DisableRateLimits {
		return authhandler.Limits{
			Signup: ratelimit.Unlimited{}, VerifyOTP: ratelimit.Unlimited{},
			ResetRequest: ratelimit.Unlimited{}, ResetConfirm: ratelimit.Unlimited{},
			TokenRefresh: ratelimit.Unlimited{},
		}
	}
	return authhandler.Limits{
		Signup:       ratelimit.NewWindowLimiter(rdb, rateLimitKeyPrefix+"signup:ip:", signupPerIPPerHour, rateLimitWindowHour),
		VerifyOTP:    ratelimit.NewWindowLimiter(rdb, rateLimitKeyPrefix+"verify-otp:phone:", verifyOTPPerPhonePerHr, rateLimitWindowHour),
		ResetRequest: ratelimit.NewWindowLimiter(rdb, rateLimitKeyPrefix+"reset-request:ip-email:", resetRequestPerHour, rateLimitWindowHour),
		ResetConfirm: ratelimit.NewWindowLimiter(rdb, rateLimitKeyPrefix+"reset-confirm:ip:", resetConfirmPer15Min, rateLimitWindow15Minute),
		TokenRefresh: ratelimit.NewWindowLimiter(rdb, rateLimitKeyPrefix+"token-refresh:ip:", tokenRefreshPerIPPerMin, rateLimitWindowMinute),
	}
}

// OTPSendBudget caps OTP SMS per phone and purpose: one per 30 s, five per
// hour (plan Phase 1). Unlimited when DISABLE_RATE_LIMITS=true (development).
func OTPSendBudget(cfg *config.Config, rdb redis.Scripter) ratelimit.Allower {
	if cfg.DisableRateLimits {
		return ratelimit.Unlimited{}
	}
	return ratelimit.NewSendBudget(rdb, otpSendBudgetKeyPrefix, otp.ResendCooldown, otp.MaxSendsPerHour, time.Hour)
}

// AuthHandler wires auth HTTP routes and their dependencies. bg runs the work
// that must not delay or shape the response (reset mail, OTP resend). tokens
// is the mobile apps' bearer token store; password change and reset revoke
// its logins along with the web sessions.
func AuthHandler(cfg *config.Config, log *slog.Logger, pool *pgxpool.Pool, rdb *redis.Client, sessions *session.Store, tokens *token.Store, bg async.Dispatcher) (*authhandler.Handler, error) {
	sms, err := SMSProvider(cfg, log)
	if err != nil {
		return nil, err
	}
	mailer, err := EmailProvider(cfg, log)
	if err != nil {
		return nil, err
	}

	accounts := postgres.NewAccountRepo(pool)
	otpRepo := postgres.NewOTPRepo(pool)
	resetTokens := postgres.NewPasswordResetTokenRepo(pool)
	otpSvc := otp.NewService(otpRepo, sms).
		WithSendBudget(OTPSendBudget(cfg, rdb)).
		WithTestPhones(cfg.OTPTestPhones)
	if len(cfg.OTPTestPhones) > 0 {
		log.Warn("OTP_TEST_PHONES is set: these numbers get the fixed code 123456 and no SMS; never use in production",
			"count", len(cfg.OTPTestPhones), "phones", cfg.OTPTestPhones) // env is already on the logger
	}
	signupSvc := signup.NewService(accounts, accounts, otpSvc).WithDispatcher(bg)

	// The login lockout is a security control, not a convenience limit, so it
	// stays on even when DISABLE_RATE_LIMITS=true.
	loginSvc := login.NewService(accounts,
		ratelimit.NewFailureLimiter(rdb, loginPerIPKeyPrefix, login.MaxFailures, login.Window),
		ratelimit.NewFailureLimiter(rdb, loginPerEmailKeyPrefix, login.MaxFailures, login.Window),
	)

	// A password change or reset signs the account out of the web and of
	// every mobile device (Phase 1).
	logins := session.Revokers{sessions, tokens}
	pwResetSvc := passwordreset.NewService(accounts, resetTokens, mailer, logins, email.Address(cfg.EmailFrom), WebLinks(cfg)).WithDispatcher(bg)
	pwChangeSvc := passwordchange.NewService(accounts, otpSvc, logins)

	return authhandler.NewHandler(authhandler.Deps{
		Signup:         signupSvc,
		Login:          loginSvc,
		PasswordReset:  pwResetSvc,
		PasswordChange: pwChangeSvc,
		Sessions:       sessions,
		Tokens:         tokens,
		Limits:         AuthLimits(cfg, rdb),
	}), nil
}
