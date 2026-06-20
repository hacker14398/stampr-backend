package session

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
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
	http.SetCookie(w, &http.Cookie{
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
	http.SetCookie(w, &http.Cookie{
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
