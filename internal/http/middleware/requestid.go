package middleware

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"net/http"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"
)

// RequestIDHeader carries the request id in both directions.
const RequestIDHeader = "X-Request-Id"

const (
	minRequestIDLen = 8
	maxRequestIDLen = 64
)

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// RequestID accepts a client's X-Request-Id only if it is 8–64 characters of
// [A-Za-z0-9._:-]; anything else (empty, too long, control characters, log
// injection attempts) is replaced by a fresh "req_…" id. The id is stored
// where chi's GetReqID finds it and echoed in the response header.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !ValidRequestID(id) {
			id = NewRequestID()
		}
		w.Header().Set(RequestIDHeader, id)
		ctx := context.WithValue(r.Context(), chimw.RequestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ValidRequestID reports whether a client-supplied id is safe to adopt.
func ValidRequestID(id string) bool {
	if len(id) < minRequestIDLen || len(id) > maxRequestIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// NewRequestID returns "req_" followed by 26 base32 characters (128 random bits).
func NewRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails on supported platforms
	return "req_" + strings.ToLower(idEncoding.EncodeToString(b[:]))
}
