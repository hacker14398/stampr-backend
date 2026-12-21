package middleware

import (
	"net/http"
	"strings"
)

// apiCSP is the policy for JSON responses: nothing may load or frame them.
const apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// SecurityHeaders sets the spec §9.11 headers on every response. HSTS is sent
// only when hsts is true (outside development: local HTTP must keep working).
func SecurityHeaders(hsts bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("Content-Security-Policy", apiCSP)
			h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=(), payment=()")
			if hsts {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains; preload")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// HTMLPreviewCSP replaces the API policy on the server-rendered application
// preview: no scripts, no external loads, inline styles only (the template
// uses a <style> block), and framing allowed only by the web app origins so
// the preview can sit in an iframe. X-Frame-Options is dropped because it
// cannot express an allow-list; frame-ancestors governs.
func HTMLPreviewCSP(frameAncestors []string) func(http.Handler) http.Handler {
	ancestors := "'none'"
	if len(frameAncestors) > 0 {
		ancestors = strings.Join(frameAncestors, " ")
	}
	policy := "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors " + ancestors
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", policy)
			w.Header().Del("X-Frame-Options")
			next.ServeHTTP(w, r)
		})
	}
}

// NoStore marks responses Cache-Control: no-store (spec §9.11) so passport
// data and session-bearing auth responses are never cached by a browser or
// proxy. Requests for which public returns true (the catalogue, cacheable by
// design) are left alone. A handler may still set its own Cache-Control.
func NoStore(public func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if public == nil || !public(r) {
				w.Header().Set("Cache-Control", "no-store")
			}
			next.ServeHTTP(w, r)
		})
	}
}
