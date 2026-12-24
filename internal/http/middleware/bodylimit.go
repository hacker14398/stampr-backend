package middleware

import (
	"fmt"
	"net/http"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers"
)

// DefaultJSONBodyLimit caps request bodies on non-upload routes (M9).
const DefaultJSONBodyLimit int64 = 1 << 20 // 1 MiB

// MaxBodyBytes caps every request body at limit bytes; limitFor may return a
// different cap for particular requests (multipart uploads), or 0 to use the
// default. A declared Content-Length over the cap is refused up front with 413
// payload_too_large; a body that turns out larger fails while being read
// (handlers.DecodeJSON maps that to the same 413).
func MaxBodyBytes(limit int64, limitFor func(*http.Request) int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody {
				next.ServeHTTP(w, r)
				return
			}
			max := limit
			if limitFor != nil {
				if l := limitFor(r); l > 0 {
					max = l
				}
			}
			if r.ContentLength > max {
				handlers.WriteAPIError(w, r, apierr.PayloadTooLarge(fmt.Sprintf("request body exceeds %d bytes", max)))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, max)
			next.ServeHTTP(w, r)
		})
	}
}
