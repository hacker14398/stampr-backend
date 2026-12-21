package session

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CookieConfig controls the user_session HTTP cookie.
type CookieConfig struct {
	Name     string
	Domain   string
	Secure   bool
	SameSite http.SameSite
	MaxAge   int // seconds; 0 clears the cookie
}

// DefaultCookieConfig returns spec-aligned defaults for the environment.
func DefaultCookieConfig(name, domain string, secure bool, ttl time.Duration) CookieConfig {
	if name == "" {
		name = CookieName
	}
	return CookieConfig{
		Name:     name,
		Domain:   domain,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
	}
}

// SetCookie writes a signed session id to the response.
func SetCookie(w http.ResponseWriter, sessionID string, cfg CookieConfig, secret string) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- HttpOnly+SameSite always; Secure from config, forced true outside development by config.Load
		Name:     cfg.Name,
		Value:    sign(sessionID, secret),
		Path:     "/",
		Domain:   cfg.Domain,
		MaxAge:   cfg.MaxAge,
		HttpOnly: true,
		Secure:   cfg.Secure,
		SameSite: cfg.SameSite,
	})
}

// ClearCookie removes the session cookie.
func ClearCookie(w http.ResponseWriter, cfg CookieConfig) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- HttpOnly+SameSite always; Secure from config, forced true outside development by config.Load
		Name:     cfg.Name,
		Value:    "",
		Path:     "/",
		Domain:   cfg.Domain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   cfg.Secure,
		SameSite: cfg.SameSite,
	})
}

// IDFromRequest reads and verifies the session cookie.
func IDFromRequest(r *http.Request, cookieName, secret string) (string, error) {
	if cookieName == "" {
		cookieName = CookieName
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return "", ErrNotFound
	}
	id, ok := verify(c.Value, secret)
	if !ok {
		return "", ErrInvalidID
	}
	return id, nil
}

func sign(id, secret string) string {
	sig := computeMAC(id, secret)
	return id + "." + sig
}

func verify(value, secret string) (string, bool) {
	id, sig, ok := strings.Cut(value, ".")
	if !ok || id == "" || sig == "" {
		return "", false
	}
	if !hmac.Equal([]byte(sig), []byte(computeMAC(id, secret))) {
		return "", false
	}
	return id, true
}

func computeMAC(id, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// SignupBindingCookie is a short-lived cookie that ties a signup to the
// browser that submitted it. verify-otp (purpose signup) refuses a code that
// belongs to a different account than the one this browser created, so a code
// triggered by someone else's signup for the same phone cannot log this
// browser into that account (H5). Clients that keep no cookies skip the check.
const SignupBindingCookie = "signup_binding"

// SignupBindingTTL covers the OTP lifetime plus a resend or two.
const SignupBindingTTL = 30 * time.Minute

const signupBindingPath = "/api/v1/auth"

// SetSignupBinding writes the signed signup-binding cookie for accountID.
func (s *Store) SetSignupBinding(w http.ResponseWriter, accountID uuid.UUID) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- HttpOnly+SameSite always; Secure from config, forced true outside development by config.Load
		Name:     SignupBindingCookie,
		Value:    sign(signupBindingPrefix+accountID.String(), s.secret),
		Path:     signupBindingPath,
		Domain:   s.cookie.Domain,
		MaxAge:   int(SignupBindingTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cookie.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// SignupBinding returns the account the request's signup-binding cookie names,
// if the cookie is present and its signature is valid.
func (s *Store) SignupBinding(r *http.Request) (uuid.UUID, bool) {
	c, err := r.Cookie(SignupBindingCookie)
	if err != nil {
		return uuid.Nil, false
	}
	v, ok := verify(c.Value, s.secret)
	if !ok || !strings.HasPrefix(v, signupBindingPrefix) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimPrefix(v, signupBindingPrefix))
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

// ClearSignupBinding removes the signup-binding cookie.
func (s *Store) ClearSignupBinding(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- HttpOnly+SameSite always; Secure from config, forced true outside development by config.Load
		Name:     SignupBindingCookie,
		Value:    "",
		Path:     signupBindingPath,
		Domain:   s.cookie.Domain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cookie.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// signupBindingPrefix keeps a binding value from ever verifying as a session
// id (both are signed with the same secret).
const signupBindingPrefix = "signup:"
