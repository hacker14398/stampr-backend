package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/itachi47/stampr-backend/internal/auth/session"
	"github.com/itachi47/stampr-backend/internal/notify/template"
)

// Config holds runtime configuration loaded from the environment.
//
// The four core values (ENV, PORT, DATABASE_URL, REDIS_URL) are all that is
// required. Every connection-tuning value is optional and falls back to the
// production-sane default shown in Load. New settings (AWS, Razorpay, MSG91,
// encryption keys, etc.) are added here step by step as their features land.
type Config struct {
	Env      string // development | staging | production
	Port     string
	LogLevel string // debug | info | warn | error

	DatabaseURL string
	RedisURL    string

	// Postgres pool tuning.
	DBMaxConns          int32
	DBMinConns          int32
	DBMaxConnLifetime   time.Duration
	DBMaxConnIdleTime   time.Duration
	DBHealthCheckPeriod time.Duration
	DBConnectTimeout    time.Duration

	// Redis tuning.
	RedisPoolSize       int
	RedisMinIdleConns   int
	RedisDialTimeout    time.Duration
	RedisReadTimeout    time.Duration
	RedisWriteTimeout   time.Duration
	RedisConnectTimeout time.Duration

	// SMS adapter (ADR-005). Provider selected by SMS_PROVIDER; see internal/wiring.
	SMSProvider        string // fake | msg91
	MSG91AuthKey       string
	MSG91SenderID      string
	MSG91FlowOverrides map[template.Key]string

	// Email adapter (ADR-005). Provider selected by EMAIL_PROVIDER; see internal/wiring.
	EmailProvider string // fake (real providers added as they land)
	EmailFrom     string // sender address for transactional mail

	// Payment adapter (ADR-005). Provider selected by PAYMENT_PROVIDER; see internal/wiring.
	PaymentProvider       string // fake | razorpay
	RazorpayKeyID         string
	RazorpayKeySecret     string
	RazorpayWebhookSecret string

	// Field-level encryption (spec §9.3). Local AES adapter in dev; KMS later.
	FieldEncryptionKey string // secret for reversible field encryption
	BlindIndexKey      string // separate secret for deterministic blind indexes

	// User sessions (Redis, spec §09.2).
	SessionSecret       string
	SessionCookieName   string
	SessionCookieDomain string
	SessionTTL          time.Duration
	SessionSecure       bool

	// Catalogue quote validity window (spec §5.5).
	QuoteTTL time.Duration

	// Document storage + antivirus adapters (ADR-005). Providers selected by
	// STORAGE_PROVIDER / SCAN_PROVIDER; see internal/wiring.
	StorageProvider         string // fake | s3
	ScanProvider            string // fake | clamav
	StorageRawBucket        string
	StorageCleanBucket      string
	StorageQuarantineBucket string
	MaxUploadBytes          int64
	DownloadURLTTL          time.Duration
}

// Load reads configuration from environment variables. It returns an error
// that names every missing required variable and every malformed optional
// value. The process should refuse to start if Load fails (fail fast).
func Load() (*Config, error) {
	// Local-dev convenience: populate from a .env file in the working directory
	// if present. Never overrides variables already set in the environment.
	loadDotEnv(".env")

	var missing []string
	var invalid []string

	req := func(key string) string {
		v := os.Getenv(key)
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}

	opt := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}

	optInt := func(key string, def int) int {
		v := os.Getenv(key)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			invalid = append(invalid, key)
			return def
		}
		return n
	}

	optDur := func(key string, def time.Duration) time.Duration {
		v := os.Getenv(key)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			invalid = append(invalid, key)
			return def
		}
		return d
	}

	optBool := func(key string, def bool) bool {
		v := os.Getenv(key)
		if v == "" {
			return def
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			invalid = append(invalid, key)
			return def
		}
		return b
	}

	env := opt("ENV", "development")

	cfg := &Config{
		Env:      env,
		Port:     opt("PORT", "8080"),
		LogLevel: opt("LOG_LEVEL", defaultLogLevel(env)),

		DatabaseURL: req("DATABASE_URL"),
		RedisURL:    req("REDIS_URL"),

		// Postgres pool tuning (defaults mirror internal/db).
		DBMaxConns:          int32(optInt("DB_MAX_CONNS", 10)),
		DBMinConns:          int32(optInt("DB_MIN_CONNS", 2)),
		DBMaxConnLifetime:   optDur("DB_MAX_CONN_LIFETIME", time.Hour),
		DBMaxConnIdleTime:   optDur("DB_MAX_CONN_IDLE_TIME", 30*time.Minute),
		DBHealthCheckPeriod: optDur("DB_HEALTH_CHECK_PERIOD", time.Minute),
		DBConnectTimeout:    optDur("DB_CONNECT_TIMEOUT", 5*time.Second),

		// Redis tuning (defaults mirror internal/cache; pool size 0 = go-redis default).
		RedisPoolSize:       optInt("REDIS_POOL_SIZE", 0),
		RedisMinIdleConns:   optInt("REDIS_MIN_IDLE_CONNS", 0),
		RedisDialTimeout:    optDur("REDIS_DIAL_TIMEOUT", 5*time.Second),
		RedisReadTimeout:    optDur("REDIS_READ_TIMEOUT", 3*time.Second),
		RedisWriteTimeout:   optDur("REDIS_WRITE_TIMEOUT", 3*time.Second),
		RedisConnectTimeout: optDur("REDIS_CONNECT_TIMEOUT", 5*time.Second),

		SMSProvider:        opt("SMS_PROVIDER", defaultSMSProvider(env)),
		MSG91AuthKey:       os.Getenv("MSG91_AUTH_KEY"),
		MSG91SenderID:      opt("MSG91_SENDER_ID", ""),
		MSG91FlowOverrides: loadMSG91FlowOverrides(),

		EmailProvider: opt("EMAIL_PROVIDER", "fake"),
		EmailFrom:     opt("EMAIL_FROM", "no-reply@example.com"),

		PaymentProvider:       opt("PAYMENT_PROVIDER", defaultPaymentProvider(env)),
		RazorpayKeyID:         os.Getenv("RAZORPAY_KEY_ID"),
		RazorpayKeySecret:     os.Getenv("RAZORPAY_KEY_SECRET"),
		RazorpayWebhookSecret: os.Getenv("RAZORPAY_WEBHOOK_SECRET"),

		SessionCookieName:   opt("SESSION_COOKIE_NAME", session.CookieName),
		SessionCookieDomain: os.Getenv("SESSION_COOKIE_DOMAIN"),
		SessionTTL:          optDur("SESSION_TTL", 30*24*time.Hour),
		SessionSecure:       optBool("SESSION_SECURE", env != "development"),

		QuoteTTL: optDur("QUOTE_TTL", 15*time.Minute),

		StorageProvider:         opt("STORAGE_PROVIDER", defaultStorageProvider(env)),
		ScanProvider:            opt("SCAN_PROVIDER", defaultScanProvider(env)),
		StorageRawBucket:        opt("STORAGE_RAW_BUCKET", "uploads-raw"),
		StorageCleanBucket:      opt("STORAGE_CLEAN_BUCKET", "uploads-clean"),
		StorageQuarantineBucket: opt("STORAGE_QUARANTINE_BUCKET", "uploads-quarantine"),
		MaxUploadBytes:          int64(optInt("MAX_UPLOAD_BYTES", 10<<20)),
		DownloadURLTTL:          optDur("DOWNLOAD_URL_TTL", 15*time.Minute),
	}

	if v := os.Getenv("SESSION_SECRET"); v != "" {
		if len(v) < 32 {
			invalid = append(invalid, "SESSION_SECRET")
		} else {
			cfg.SessionSecret = v
		}
	} else if env == "development" {
		cfg.SessionSecret = devSessionSecret
	} else {
		missing = append(missing, "SESSION_SECRET")
	}

	if cfg.SMSProvider == "msg91" && cfg.MSG91AuthKey == "" {
		missing = append(missing, "MSG91_AUTH_KEY (required when SMS_PROVIDER=msg91)")
	}

	// Razorpay secrets are required only when the live gateway is selected; the
	// fake gateway (default in dev) needs none.
	if cfg.PaymentProvider == "razorpay" {
		if cfg.RazorpayKeySecret == "" {
			missing = append(missing, "RAZORPAY_KEY_SECRET (required when PAYMENT_PROVIDER=razorpay)")
		}
		if cfg.RazorpayWebhookSecret == "" {
			missing = append(missing, "RAZORPAY_WEBHOOK_SECRET (required when PAYMENT_PROVIDER=razorpay)")
		}
	}

	// Real S3 storage needs its buckets; the in-memory fake (default in dev) does not.
	if cfg.StorageProvider == "s3" {
		if cfg.StorageRawBucket == "" || cfg.StorageCleanBucket == "" || cfg.StorageQuarantineBucket == "" {
			missing = append(missing, "STORAGE_RAW_BUCKET/STORAGE_CLEAN_BUCKET/STORAGE_QUARANTINE_BUCKET (required when STORAGE_PROVIDER=s3)")
		}
	}

	// Field-encryption secrets: required outside development, dev-default locally.
	cfg.FieldEncryptionKey = os.Getenv("FIELD_ENCRYPTION_KEY")
	cfg.BlindIndexKey = os.Getenv("BLIND_INDEX_KEY")
	if env == "development" {
		if cfg.FieldEncryptionKey == "" {
			cfg.FieldEncryptionKey = devFieldEncryptionKey
		}
		if cfg.BlindIndexKey == "" {
			cfg.BlindIndexKey = devBlindIndexKey
		}
	} else {
		if cfg.FieldEncryptionKey == "" {
			missing = append(missing, "FIELD_ENCRYPTION_KEY")
		}
		if cfg.BlindIndexKey == "" {
			missing = append(missing, "BLIND_INDEX_KEY")
		}
	}

	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required env vars: %s", strings.Join(missing, ", "))
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("invalid env var values: %s", strings.Join(invalid, ", "))
	}

	return cfg, nil
}

// IsProd reports whether the app is running in the production environment.
func (c *Config) IsProd() bool {
	return c.Env == "production"
}

// defaultLogLevel is debug locally, info in staging/production.
func defaultLogLevel(env string) string {
	if env == "production" || env == "staging" {
		return "info"
	}
	return "debug"
}

func defaultSMSProvider(env string) string {
	if env == "production" || env == "staging" {
		return "msg91"
	}
	return "fake"
}

func defaultPaymentProvider(env string) string {
	if env == "production" || env == "staging" {
		return "razorpay"
	}
	return "fake"
}

func defaultStorageProvider(env string) string {
	if env == "production" || env == "staging" {
		return "s3"
	}
	return "fake"
}

func defaultScanProvider(env string) string {
	if env == "production" || env == "staging" {
		return "clamav"
	}
	return "fake"
}

// loadMSG91FlowOverrides reads MSG91_FLOW_<KEY> env vars for each catalog entry.
// MSG91_OTP_FLOW_ID is accepted as a legacy alias for MSG91_FLOW_OTP_SIGNUP.
func loadMSG91FlowOverrides() map[template.Key]string {
	out := make(map[template.Key]string)
	for _, tmpl := range template.AllSMS() {
		if v := os.Getenv(template.EnvVarForKey(tmpl.Key)); v != "" {
			out[tmpl.Key] = v
		}
	}
	if v := os.Getenv("MSG91_OTP_FLOW_ID"); v != "" {
		out[template.OTPSignup] = v
	}
	return out
}

const devSessionSecret = "dev-only-insecure-session-secret-32chars!"

// Dev-only field-encryption secrets. Never used outside development (Load
// requires real values for staging/production).
const (
	devFieldEncryptionKey = "dev-only-insecure-field-encryption-key"
	devBlindIndexKey      = "dev-only-insecure-blind-index-key"
)
