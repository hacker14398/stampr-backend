package config

import (
	"strings"
	"testing"
	"time"
)

// env returns a getenv over base with overrides applied ("" deletes a key).
func env(base map[string]string, overrides ...string) func(string) string {
	m := make(map[string]string, len(base))
	for k, v := range base {
		m[k] = v
	}
	for i := 0; i+1 < len(overrides); i += 2 {
		if overrides[i+1] == "" {
			delete(m, overrides[i])
		} else {
			m[overrides[i]] = overrides[i+1]
		}
	}
	return func(k string) string { return m[k] }
}

var devEnv = map[string]string{
	"ENV":          "development",
	"DATABASE_URL": "postgres://localhost/stampr",
	"REDIS_URL":    "redis://localhost:6379/0",
}

// prodEnv is a complete, safe production configuration.
var prodEnv = map[string]string{
	"ENV":                     "production",
	"DATABASE_URL":            "postgres://db/stampr",
	"REDIS_URL":               "redis://cache:6379/0",
	"SESSION_SECRET":          "0123456789abcdef0123456789abcdef-session",
	"FIELD_ENCRYPTION_KEY":    "0123456789abcdef0123456789abcdef-field",
	"BLIND_INDEX_KEY":         "0123456789abcdef0123456789abcdef-blind",
	"SMS_PROVIDER":            "msg91",
	"MSG91_AUTH_KEY":          "key",
	"EMAIL_PROVIDER":          "smtp",
	"SMTP_HOST":               "email-smtp.ap-south-1.amazonaws.com",
	"SMTP_USERNAME":           "smtp-user",
	"SMTP_PASSWORD":           "smtp-password",
	"EMAIL_FROM":              "Stampr <no-reply@stampr.in>",
	"WEB_BASE_URL":            "https://stampr.in",
	"STORAGE_PROVIDER":        "s3",
	"SCAN_PROVIDER":           "clamav",
	"PAYMENT_PROVIDER":        "razorpay",
	"RAZORPAY_KEY_SECRET":     "secret",
	"RAZORPAY_WEBHOOK_SECRET": "whsecret",
	"CORS_ALLOWED_ORIGINS":    "https://stampr.in,https://app.stampr.in",
}

func TestLoadRequiresExplicitEnv(t *testing.T) {
	for _, v := range []string{"", "prod", "dev", "Production"} {
		_, err := load(env(devEnv, "ENV", v))
		if err == nil || !strings.Contains(err.Error(), "ENV") {
			t.Errorf("ENV=%q: got %v, want an ENV error", v, err)
		}
	}
}

func TestLoadDevelopmentDefaults(t *testing.T) {
	cfg, err := load(env(devEnv))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.IsDev() || cfg.SessionSecure || cfg.SessionSecret != devSessionSecret {
		t.Errorf("dev defaults: %+v", cfg)
	}
	for _, p := range []string{cfg.SMSProvider, cfg.EmailProvider, cfg.StorageProvider, cfg.ScanProvider, cfg.PaymentProvider} {
		if p != "fake" {
			t.Errorf("dev provider default %q, want fake", p)
		}
	}
	want := []string{"http://localhost:3000", "http://localhost:3001", "http://localhost:8081", "http://127.0.0.1:3000", "http://127.0.0.1:3001"}
	if strings.Join(cfg.CORSAllowedOrigins, ",") != strings.Join(want, ",") {
		t.Errorf("dev CORS origins %v", cfg.CORSAllowedOrigins)
	}
	if len(cfg.TrustedProxyCIDRs) != 0 {
		t.Errorf("trusted proxies default %v, want none", cfg.TrustedProxyCIDRs)
	}
}

func TestLoadProductionAcceptsSafeConfig(t *testing.T) {
	cfg, err := load(env(prodEnv))
	if err != nil {
		t.Fatalf("safe production config refused: %v", err)
	}
	if !cfg.IsProd() || !cfg.SessionSecure {
		t.Errorf("production config: %+v", cfg)
	}
}

func TestLoadRefusesUnsafeOutsideDevelopment(t *testing.T) {
	cases := []struct {
		name      string
		base      map[string]string
		overrides []string
		wantErr   string
	}{
		{"dev session secret", prodEnv, []string{"SESSION_SECRET", devSessionSecret}, "SESSION_SECRET is a development default"},
		{"dev-only prefixed key", prodEnv, []string{"FIELD_ENCRYPTION_KEY", "dev-only-but-long-enough-0123456789abcdef"}, "FIELD_ENCRYPTION_KEY is a development default"},
		{"short field key", prodEnv, []string{"FIELD_ENCRYPTION_KEY", "short"}, "FIELD_ENCRYPTION_KEY must be at least 32"},
		{"same field and index key", prodEnv, []string{"BLIND_INDEX_KEY", prodEnv["FIELD_ENCRYPTION_KEY"]}, "must differ"},
		{"short session secret", prodEnv, []string{"SESSION_SECRET", "too-short"}, "SESSION_SECRET (must be at least 32"},
		{"missing session secret", prodEnv, []string{"SESSION_SECRET", ""}, "missing required env vars: SESSION_SECRET"},
		{"insecure cookie", prodEnv, []string{"SESSION_SECURE", "false"}, "SESSION_SECURE=false"},
		{"fake sms", prodEnv, []string{"SMS_PROVIDER", "fake"}, "SMS_PROVIDER=fake"},
		{"fake sms allowed flag in production", prodEnv, []string{"SMS_PROVIDER", "fake", "ALLOW_FAKE_SMS", "true"}, "ALLOW_FAKE_SMS=true is allowed only in staging"},
		{"fake email", prodEnv, []string{"EMAIL_PROVIDER", "fake"}, "EMAIL_PROVIDER=fake"},
		{"email unset (no fake default)", prodEnv, []string{"EMAIL_PROVIDER", ""}, "EMAIL_PROVIDER must be set"},
		{"fake storage", prodEnv, []string{"STORAGE_PROVIDER", "fake"}, "STORAGE_PROVIDER=fake"},
		{"fake scan", prodEnv, []string{"SCAN_PROVIDER", "fake"}, "SCAN_PROVIDER=fake"},
		{"fake payment", prodEnv, []string{"PAYMENT_PROVIDER", "fake"}, "PAYMENT_PROVIDER=fake"},
		{"no CORS origins", prodEnv, []string{"CORS_ALLOWED_ORIGINS", ""}, "CORS_ALLOWED_ORIGINS must list"},
		{"wildcard CORS", prodEnv, []string{"CORS_ALLOWED_ORIGINS", "*"}, "wildcards are not allowed"},
		{"http origin in production", prodEnv, []string{"CORS_ALLOWED_ORIGINS", "http://stampr.in"}, "must be https"},
		{"origin with path", prodEnv, []string{"CORS_ALLOWED_ORIGINS", "https://stampr.in/app"}, "no path"},
		{"rate limits off", prodEnv, []string{"DISABLE_RATE_LIMITS", "true"}, "DISABLE_RATE_LIMITS=true is allowed only in development"},
		{"bad proxy CIDR", prodEnv, []string{"TRUSTED_PROXY_CIDRS", "10.0.0.0/33"}, "TRUSTED_PROXY_CIDRS"},
		{"staging fake sms without flag", prodEnv, []string{"ENV", "staging", "SMS_PROVIDER", "fake"}, "SMS_PROVIDER=fake"},
		{"wildcard CORS in development", devEnv, []string{"CORS_ALLOWED_ORIGINS", "*"}, "wildcards are not allowed"},
		// Phase 1: email, links and OTP test phones.
		{"unknown email provider", prodEnv, []string{"EMAIL_PROVIDER", "ses"}, "EMAIL_PROVIDER (\"ses\"; want fake or smtp)"},
		{"smtp without host", prodEnv, []string{"SMTP_HOST", ""}, "SMTP_HOST (required when EMAIL_PROVIDER=smtp)"},
		{"smtp bad port", prodEnv, []string{"SMTP_PORT", "70000"}, "SMTP_PORT"},
		{"smtp bad tls mode", prodEnv, []string{"SMTP_TLS", "maybe"}, "SMTP_TLS (want starttls, tls or none)"},
		{"smtp username without password", prodEnv, []string{"SMTP_PASSWORD", ""}, "set both or neither"},
		{"smtp without TLS outside development", prodEnv, []string{"SMTP_TLS", "none"}, "SMTP_TLS=none"},
		{"smtp without TLS in staging", prodEnv, []string{"ENV", "staging", "SMTP_TLS", "none"}, "SMTP_TLS=none"},
		{"email from not set", prodEnv, []string{"EMAIL_FROM", ""}, "missing required env vars: EMAIL_FROM"},
		{"email from not an address", prodEnv, []string{"EMAIL_FROM", "not an address"}, "EMAIL_FROM (not an email address)"},
		{"web base url not set", prodEnv, []string{"WEB_BASE_URL", ""}, "missing required env vars: WEB_BASE_URL"},
		{"web base url not absolute", prodEnv, []string{"WEB_BASE_URL", "stampr.in"}, "WEB_BASE_URL"},
		{"web base url http in production", prodEnv, []string{"WEB_BASE_URL", "http://stampr.in"}, "production links must be https"},
		{"web base url with query", prodEnv, []string{"WEB_BASE_URL", "https://stampr.in/?a=1"}, "no query"},
		{"otp test phones in production", prodEnv, []string{"OTP_TEST_PHONES", "+919999900001"}, "OTP_TEST_PHONES is allowed only in development and staging"},
		{"otp test phone not E.164", devEnv, []string{"OTP_TEST_PHONES", "+919999900001,9999900002"}, "OTP_TEST_PHONES (\"9999900002\" is not an E.164 number)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(env(tc.base, tc.overrides...))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadStagingAllowsFakeSMSWithFlag(t *testing.T) {
	cfg, err := load(env(prodEnv, "ENV", "staging", "SMS_PROVIDER", "fake", "ALLOW_FAKE_SMS", "true",
		"CORS_ALLOWED_ORIGINS", "http://staging.internal:3000"))
	if err != nil {
		t.Fatalf("staging with ALLOW_FAKE_SMS refused: %v", err)
	}
	if cfg.SMSProvider != "fake" || !cfg.AllowFakeSMS {
		t.Errorf("staging config: %+v", cfg)
	}
}

func TestLoadProvidersDoNotDefaultToFakeOutsideDevelopment(t *testing.T) {
	base := env(prodEnv, "SMS_PROVIDER", "", "STORAGE_PROVIDER", "", "SCAN_PROVIDER", "", "PAYMENT_PROVIDER", "")
	cfg, err := load(base)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"sms": cfg.SMSProvider, "storage": cfg.StorageProvider, "scan": cfg.ScanProvider, "payment": cfg.PaymentProvider} {
		if p == "fake" || p == "" {
			t.Errorf("%s provider defaulted to %q in production", name, p)
		}
	}
}

func TestLoadTrustedProxies(t *testing.T) {
	cfg, err := load(env(devEnv, "TRUSTED_PROXY_CIDRS", "10.0.0.0/8, 192.168.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TrustedProxyCIDRs) != 2 {
		t.Fatalf("got %v", cfg.TrustedProxyCIDRs)
	}
}

func TestLoadPhase1Defaults(t *testing.T) {
	cfg, err := load(env(devEnv))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebBaseURL != "http://localhost:3000" || cfg.EmailFrom != "no-reply@example.com" || len(cfg.OTPTestPhones) != 0 {
		t.Fatalf("dev defaults: web %q from %q test phones %v", cfg.WebBaseURL, cfg.EmailFrom, cfg.OTPTestPhones)
	}

	// Mailpit locally: SMTP without TLS or credentials is fine in development.
	cfg, err = load(env(devEnv, "EMAIL_PROVIDER", "smtp", "SMTP_HOST", "localhost", "SMTP_PORT", "1025", "SMTP_TLS", "none",
		"WEB_BASE_URL", "http://localhost:3000/"))
	if err != nil {
		t.Fatalf("mailpit config refused: %v", err)
	}
	if cfg.SMTPPort != 1025 || cfg.SMTPTLS != "none" || cfg.SMTPTimeout != 10*time.Second || cfg.WebBaseURL != "http://localhost:3000" {
		t.Fatalf("smtp config %+v", cfg)
	}

	cfg, err = load(env(prodEnv))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTPPort != 587 || cfg.SMTPTLS != "starttls" || cfg.WebBaseURL != "https://stampr.in" {
		t.Fatalf("production smtp defaults %+v", cfg)
	}
}

func TestLoadOTPTestPhonesInStaging(t *testing.T) {
	cfg, err := load(env(prodEnv, "ENV", "staging", "OTP_TEST_PHONES", " +919999900001, +919999900002 "))
	if err != nil {
		t.Fatalf("staging test phones refused: %v", err)
	}
	if len(cfg.OTPTestPhones) != 2 || cfg.OTPTestPhones[1] != "+919999900002" {
		t.Fatalf("test phones %v", cfg.OTPTestPhones)
	}
}
