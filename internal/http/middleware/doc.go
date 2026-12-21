// Package middleware holds the HTTP platform middleware (TECHNICAL-DESIGN
// §6.4): request ids, trusted-proxy client IP, panic recovery, security
// headers, CORS, CSRF and the JSON body limit. The router in internal/server
// composes them; each is independent and unit-tested here.
package middleware
