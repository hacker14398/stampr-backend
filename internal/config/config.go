package config

import (
	"fmt"
	"math"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
)

// Environments. ENV must be set to one of these explicitly (H9).
const (
	EnvDevelopment = "development"
	EnvStaging     = "staging"
	EnvProduction  = "production"
)

// Config holds runtime configuration loaded from the environment.
//
// ENV, DATABASE_URL and REDIS_URL are always required. Outside development the
// loader also fails closed (H9): real secrets, secure cookies, an explicit
// CORS allow-list and real (non-fake) providers are required. Every
// connection-tuning value is optional and falls back to the default in Load.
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
	// OTPTestPhones are E.164 numbers whose OTP is always 123456 and never
	// sent by SMS (store review and QA accounts). Development and staging
	// only; Load refuses it in production.
	OTPTestPhones []string

	// Email adapter (ADR-005). Provider selected by EMAIL_PROVIDER; see internal/wiring.
	EmailProvider string // fake | smtp
	EmailFrom     string // sender address for transactional mail ("Name <addr>" allowed)

	// SMTP (EMAIL_PROVIDER=smtp): any SMTP relay, e.g. Amazon SES's SMTP
	// endpoint, or Mailpit locally.
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPTLS      string // starttls (default) | tls (implicit, port 465) | none (development only)
	SMTPTimeout  time.Duration

	// WebBaseURL is the web app's origin (plus optional path) used to build
	// links in emails: password reset and email verification.
	WebBaseURL string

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

	// HTTP platform (M9, H4, H10).
	CORSAllowedOrigins []string // exact browser origins allowed with credentials
	TrustedProxyCIDRs  []string // proxies whose X-Forwarded-For is believed; empty = none
	AllowFakeSMS       bool     // staging only: accept SMS_PROVIDER=fake
	DisableRateLimits  bool     // development only: switch off per-route limits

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
	return load(os.Getenv)
}

// load builds the config from getenv (os.Getenv in production; a map in tests).
func load(getenv func(string) string) (*Config, error) {
	var missing []string
	var invalid []string

	req := func(key string) string {
		v := getenv(key)
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}

	opt := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}

	optInt := func(key string, def int) int {
		v := getenv(key)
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
		v := getenv(key)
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
		v := getenv(key)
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

	// ENV has no default: a deployment that forgets it must not silently get
	// development secrets and fake providers (H9).
	env := strings.TrimSpace(getenv("ENV"))
	switch env {
	case EnvDevelopment, EnvStaging, EnvProduction:
	case "":
		return nil, fmt.Errorf("ENV must be set explicitly to %s, %s or %s", EnvDevelopment, EnvStaging, EnvProduction)
	default:
		return nil, fmt.Errorf("ENV=%q is not valid; set it to %s, %s or %s", env, EnvDevelopment, EnvStaging, EnvProduction)
	}
	dev := env == EnvDevelopment

	cfg := &Config{
		Env:      env,
		Port:     opt("PORT", "8080"),
		LogLevel: opt("LOG_LEVEL", defaultLogLevel(env)),

		DatabaseURL: req("DATABASE_URL"),
		RedisURL:    req("REDIS_URL"),

		// Postgres pool tuning (defaults mirror internal/db).
		DBMaxConns:          clampInt32(optInt("DB_MAX_CONNS", 10)),
		DBMinConns:          clampInt32(optInt("DB_MIN_CONNS", 2)),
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
		MSG91AuthKey:       getenv("MSG91_AUTH_KEY"),
		MSG91SenderID:      opt("MSG91_SENDER_ID", ""),
		MSG91FlowOverrides: loadMSG91FlowOverrides(getenv),
		OTPTestPhones:      splitList(getenv("OTP_TEST_PHONES")),

		// Fake email is the default only in development; elsewhere it must be
		// chosen explicitly and is then refused below.
		EmailProvider: opt("EMAIL_PROVIDER", defaultEmailProvider(env)),
		EmailFrom:     opt("EMAIL_FROM", devEmailFrom),
		SMTPHost:      getenv("SMTP_HOST"),
		SMTPPort:      optInt("SMTP_PORT", 587),
		SMTPUsername:  getenv("SMTP_USERNAME"),
		SMTPPassword:  getenv("SMTP_PASSWORD"),
		SMTPTLS:       strings.ToLower(opt("SMTP_TLS", "starttls")),
		SMTPTimeout:   optDur("SMTP_TIMEOUT", 10*time.Second),

		WebBaseURL: strings.TrimRight(opt("WEB_BASE_URL", defaultWebBaseURL(env)), "/"),

		PaymentProvider:       opt("PAYMENT_PROVIDER", defaultPaymentProvider(env)),
		RazorpayKeyID:         getenv("RAZORPAY_KEY_ID"),
		RazorpayKeySecret:     getenv("RAZORPAY_KEY_SECRET"),
		RazorpayWebhookSecret: getenv("RAZORPAY_WEBHOOK_SECRET"),

		SessionCookieName:   opt("SESSION_COOKIE_NAME", session.CookieName),
		SessionCookieDomain: getenv("SESSION_COOKIE_DOMAIN"),
		SessionTTL:          optDur("SESSION_TTL", 30*24*time.Hour),
		SessionSecure:       optBool("SESSION_SECURE", !dev),

		QuoteTTL: optDur("QUOTE_TTL", 15*time.Minute),

		StorageProvider:         opt("STORAGE_PROVIDER", defaultStorageProvider(env)),
		ScanProvider:            opt("SCAN_PROVIDER", defaultScanProvider(env)),
		StorageRawBucket:        opt("STORAGE_RAW_BUCKET", "uploads-raw"),
		StorageCleanBucket:      opt("STORAGE_CLEAN_BUCKET", "uploads-clean"),
		StorageQuarantineBucket: opt("STORAGE_QUARANTINE_BUCKET", "uploads-quarantine"),
		MaxUploadBytes:          int64(optInt("MAX_UPLOAD_BYTES", 10<<20)),
		DownloadURLTTL:          optDur("DOWNLOAD_URL_TTL", 15*time.Minute),

		CORSAllowedOrigins: splitList(opt("CORS_ALLOWED_ORIGINS", defaultCORSOrigins(env))),
		TrustedProxyCIDRs:  splitList(getenv("TRUSTED_PROXY_CIDRS")),
		AllowFakeSMS:       optBool("ALLOW_FAKE_SMS", false),
		DisableRateLimits:  optBool("DISABLE_RATE_LIMITS", false),
	}

	if v := getenv("SESSION_SECRET"); v != "" {
		if len(v) < minSecretLen {
			invalid = append(invalid, "SESSION_SECRET (must be at least 32 characters)")
		} else {
			cfg.SessionSecret = v
		}
	} else if dev {
		cfg.SessionSecret = devSessionSecret
	} else {
		missing = append(missing, "SESSION_SECRET")
	}

	if cfg.SMSProvider == "msg91" && cfg.MSG91AuthKey == "" {
		missing = append(missing, "MSG91_AUTH_KEY (required when SMS_PROVIDER=msg91)")
	}
	for _, p := range cfg.OTPTestPhones {
		if !e164.MatchString(p) {
			invalid = append(invalid, fmt.Sprintf("OTP_TEST_PHONES (%q is not an E.164 number)", p))
		}
	}

	switch cfg.EmailProvider {
	case "", "fake":
	case "smtp":
		if cfg.SMTPHost == "" {
			missing = append(missing, "SMTP_HOST (required when EMAIL_PROVIDER=smtp)")
		}
		if cfg.SMTPPort < 1 || cfg.SMTPPort > 65535 {
			invalid = append(invalid, "SMTP_PORT (must be 1-65535)")
		}
		switch cfg.SMTPTLS {
		case "starttls", "tls", "none":
		default:
			invalid = append(invalid, "SMTP_TLS (want starttls, tls or none)")
		}
		if (cfg.SMTPUsername == "") != (cfg.SMTPPassword == "") {
			invalid = append(invalid, "SMTP_USERNAME/SMTP_PASSWORD (set both or neither)")
		}
		if cfg.SMTPTimeout <= 0 {
			invalid = append(invalid, "SMTP_TIMEOUT (must be positive)")
		}
	default:
		invalid = append(invalid, fmt.Sprintf("EMAIL_PROVIDER (%q; want fake or smtp)", cfg.EmailProvider))
	}
	if _, err := mail.ParseAddress(cfg.EmailFrom); err != nil {
		invalid = append(invalid, "EMAIL_FROM (not an email address)")
	}
	if !dev && getenv("EMAIL_FROM") == "" {
		missing = append(missing, "EMAIL_FROM")
	}
	if cfg.WebBaseURL == "" {
		missing = append(missing, "WEB_BASE_URL")
	} else if err := validateWebBaseURL(cfg.WebBaseURL, env); err != nil {
		invalid = append(invalid, "WEB_BASE_URL ("+err.Error()+")")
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
	cfg.FieldEncryptionKey = getenv("FIELD_ENCRYPTION_KEY")
	cfg.BlindIndexKey = getenv("BLIND_INDEX_KEY")
	if dev {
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

	if err := validateOrigins(cfg.CORSAllowedOrigins, env); err != nil {
		invalid = append(invalid, "CORS_ALLOWED_ORIGINS ("+err.Error()+")")
	}
	if err := validateCIDRs(cfg.TrustedProxyCIDRs); err != nil {
		invalid = append(invalid, "TRUSTED_PROXY_CIDRS ("+err.Error()+")")
	}

	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required env vars: %s", strings.Join(missing, ", "))
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("invalid env var values: %s", strings.Join(invalid, ", "))
	}
	if problems := cfg.unsafeOutsideDevelopment(); len(problems) > 0 {
		return nil, fmt.Errorf("refusing to start with ENV=%s: %s", env, strings.Join(problems, "; "))
	}

	return cfg, nil
}

// unsafeOutsideDevelopment lists every setting that is only acceptable on a
// developer machine (H9). Empty in development.
func (c *Config) unsafeOutsideDevelopment() []string {
	var p []string
	if c.Env != EnvDevelopment && c.DisableRateLimits {
		p = append(p, "DISABLE_RATE_LIMITS=true is allowed only in development")
	}
	if c.AllowFakeSMS && c.Env == EnvProduction {
		p = append(p, "ALLOW_FAKE_SMS=true is allowed only in staging")
	}
	if len(c.OTPTestPhones) > 0 && c.Env == EnvProduction {
		p = append(p, "OTP_TEST_PHONES is allowed only in development and staging")
	}
	if c.Env == EnvDevelopment {
		return p
	}

	if c.EmailProvider == "smtp" && c.SMTPTLS == "none" {
		p = append(p, "SMTP_TLS=none (mail and SMTP credentials would cross the network unencrypted)")
	}

	for _, s := range []struct{ name, val, dev string }{
		{"SESSION_SECRET", c.SessionSecret, devSessionSecret},
		{"FIELD_ENCRYPTION_KEY", c.FieldEncryptionKey, devFieldEncryptionKey},
		{"BLIND_INDEX_KEY", c.BlindIndexKey, devBlindIndexKey},
	} {
		if s.val == s.dev || strings.HasPrefix(strings.ToLower(s.val), "dev-only") {
			p = append(p, s.name+" is a development default")
		} else if len(s.val) < minSecretLen {
			p = append(p, s.name+" must be at least 32 characters")
		}
	}
	if c.FieldEncryptionKey != "" && c.FieldEncryptionKey == c.BlindIndexKey {
		p = append(p, "FIELD_ENCRYPTION_KEY and BLIND_INDEX_KEY must differ")
	}
	if !c.SessionSecure {
		p = append(p, "SESSION_SECURE=false (session cookies must be Secure)")
	}

	switch {
	case c.SMSProvider != "fake":
	case c.Env == EnvStaging && c.AllowFakeSMS:
		// Staging-only allowance: OTPs are logged instead of sent.
	default:
		p = append(p, "SMS_PROVIDER=fake (allowed outside development only with ENV=staging and ALLOW_FAKE_SMS=true)")
	}
	for _, a := range []struct{ name, val string }{
		{"EMAIL_PROVIDER", c.EmailProvider},
		{"STORAGE_PROVIDER", c.StorageProvider},
		{"SCAN_PROVIDER", c.ScanProvider},
		{"PAYMENT_PROVIDER", c.PaymentProvider},
	} {
		switch a.val {
		case "":
			p = append(p, a.name+" must be set")
		case "fake":
			p = append(p, a.name+"=fake")
		}
	}
	if len(c.CORSAllowedOrigins) == 0 {
		p = append(p, "CORS_ALLOWED_ORIGINS must list the web app origins")
	}
	return p
}

// IsDev reports whether the app is running in development.
func (c *Config) IsDev() bool {
	return c.Env == EnvDevelopment
}

// IsProd reports whether the app is running in the production environment.
func (c *Config) IsProd() bool {
	return c.Env == EnvProduction
}

// defaultWebBaseURL is the local web app in development and nothing
// elsewhere (WEB_BASE_URL is then required).
func defaultWebBaseURL(env string) string {
	if env == EnvDevelopment {
		return "http://localhost:3000"
	}
	return ""
}

// validateWebBaseURL checks WEB_BASE_URL: an absolute http(s) URL with a host
// and no query, fragment or credentials (a path prefix is fine); https in
// production.
func validateWebBaseURL(v, env string) error {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%q: want an absolute http(s) URL", v)
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("%q: no query, fragment or credentials", v)
	}
	if env == EnvProduction && u.Scheme != "https" {
		return fmt.Errorf("%q: production links must be https", v)
	}
	return nil
}

// e164 is the phone format accepted everywhere (matches internal/http/validate).
var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// devEmailFrom is the development sender; outside development EMAIL_FROM must
// be set explicitly.
const devEmailFrom = "no-reply@example.com"

// defaultLogLevel is debug locally, info in staging/production.
func defaultLogLevel(env string) string {
	if env == EnvProduction || env == EnvStaging {
		return "info"
	}
	return "debug"
}

// defaultCORSOrigins is the local web/staff/Expo dev servers in development
// and nothing elsewhere (CORS_ALLOWED_ORIGINS is then required).
func defaultCORSOrigins(env string) string {
	if env == EnvDevelopment {
		return "http://localhost:3000,http://localhost:3001,http://localhost:8081,http://127.0.0.1:3000,http://127.0.0.1:3001"
	}
	return ""
}

func defaultEmailProvider(env string) string {
	if env == EnvDevelopment {
		return "fake"
	}
	return ""
}

func defaultSMSProvider(env string) string {
	if env == EnvProduction || env == EnvStaging {
		return "msg91"
	}
	return "fake"
}

func defaultPaymentProvider(env string) string {
	if env == EnvProduction || env == EnvStaging {
		return "razorpay"
	}
	return "fake"
}

func defaultStorageProvider(env string) string {
	if env == EnvProduction || env == EnvStaging {
		return "s3"
	}
	return "fake"
}

func defaultScanProvider(env string) string {
	if env == EnvProduction || env == EnvStaging {
		return "clamav"
	}
	return "fake"
}

// loadMSG91FlowOverrides reads MSG91_FLOW_<KEY> env vars for each catalog entry.
// MSG91_OTP_FLOW_ID is accepted as a legacy alias for MSG91_FLOW_OTP_SIGNUP.
func loadMSG91FlowOverrides(getenv func(string) string) map[template.Key]string {
	out := make(map[template.Key]string)
	for _, tmpl := range template.AllSMS() {
		if v := getenv(template.EnvVarForKey(tmpl.Key)); v != "" {
			out[tmpl.Key] = v
		}
	}
	if v := getenv("MSG91_OTP_FLOW_ID"); v != "" {
		out[template.OTPSignup] = v
	}
	return out
}

// minSecretLen is the shortest accepted secret (session signing, field keys).
const minSecretLen = 32

// splitList splits a comma-separated env value, dropping blanks.
func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// validateOrigins checks CORS origins: scheme://host[:port] only, never "*"
// (browsers forbid a wildcard with credentials, and we always send
// credentials), and HTTPS only in production.
func validateOrigins(origins []string, env string) error {
	for _, o := range origins {
		if o == "*" || strings.Contains(o, "*") {
			return fmt.Errorf("%q: wildcards are not allowed with credentials", o)
		}
		u, err := url.Parse(o)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%q: want scheme://host[:port]", o)
		}
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return fmt.Errorf("%q: an origin has no path, query or credentials", o)
		}
		if env == EnvProduction && u.Scheme != "https" {
			return fmt.Errorf("%q: production origins must be https", o)
		}
	}
	return nil
}

// validateCIDRs checks TRUSTED_PROXY_CIDRS entries (CIDRs or bare IPs).
func validateCIDRs(entries []string) error {
	for _, e := range entries {
		if strings.Contains(e, "/") {
			if _, err := netip.ParsePrefix(e); err != nil {
				return fmt.Errorf("%q is not a CIDR", e)
			}
			continue
		}
		if _, err := netip.ParseAddr(e); err != nil {
			return fmt.Errorf("%q is not an IP or CIDR", e)
		}
	}
	return nil
}

// clampInt32 converts a configured pool size without overflow.
func clampInt32(n int) int32 {
	switch {
	case n > math.MaxInt32:
		return math.MaxInt32
	case n < 0:
		return 0
	}
	return int32(n)
}

// Development-only secrets. Never accepted outside development (Load refuses
// them), so they are not credentials.
const devSessionSecret = "dev-only-insecure-session-secret-32chars!" // #nosec G101 -- dev-only default, refused outside development

// Dev-only field-encryption secrets. Never used outside development (Load
// requires real values for staging/production).
const (
	devFieldEncryptionKey = "dev-only-insecure-field-encryption-key" // #nosec G101 -- dev-only default, refused outside development
	devBlindIndexKey      = "dev-only-insecure-blind-index-key"      // #nosec G101 -- dev-only default, refused outside development
)
