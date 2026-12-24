// Package apierr defines canonical API error codes and a typed error that
// handlers map to the standard JSON envelope (see TECHNICAL-DESIGN.md §6.1).
package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hacker14398/stampr-backend/internal/repo"
)

// Code is a machine-readable error identifier returned in every 4xx/5xx body.
type Code string

const (
	CodeValidationFailed Code = "validation_failed"
	CodeUnauthenticated  Code = "unauthenticated"
	// CodeInvalidRefreshToken is a 401 from POST /auth/token/refresh for a
	// refresh token that is unknown, expired, retired or revoked.
	CodeInvalidRefreshToken Code = "invalid_refresh_token"
	CodeForbidden           Code = "forbidden"
	// CodeOriginNotAllowed is a 403 for a browser request whose Origin (or
	// Referer) is not on the CORS allow-list: a CSRF rejection, or a CORS
	// preflight from an unknown site.
	CodeOriginNotAllowed     Code = "origin_not_allowed"
	CodeNotFound             Code = "not_found"
	CodeMethodNotAllowed     Code = "method_not_allowed"
	CodeConflict             Code = "conflict"
	CodeIdempotencyKeyReplay Code = "idempotency_key_replay"
	CodePayloadTooLarge      Code = "payload_too_large"
	CodeUnsupportedMediaType Code = "unsupported_media_type"
	CodeRateLimited          Code = "rate_limited"
	CodeDependencyFailure    Code = "dependency_failure"
	CodeInternal             Code = "internal_error"
)

// FieldDetail is one validation issue tied to a request field.
type FieldDetail struct {
	Field string `json:"field"`
	Issue string `json:"issue"`
}

// Error is the handler-boundary error type. Map repo and domain failures into
// this at the edge; never send raw errors to clients.
type Error struct {
	Code    Code
	Message string
	Details []FieldDetail
	Status  int
	Cause   error
	// RetryAfter, when > 0, is written as the Retry-After response header.
	// Set on rate_limited responses (spec §6.1).
	RetryAfter time.Duration
}

// ErrorCode returns the machine-readable code (used by the request logger).
func (e *Error) ErrorCode() string { return string(e.Code) }

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return string(e.Code)
}

// Unwrap supports errors.Is / errors.As for the underlying cause.
func (e *Error) Unwrap() error { return e.Cause }

// ValidationFailed returns a 400 validation_failed error with field details.
func ValidationFailed(message string, details []FieldDetail) *Error {
	if message == "" {
		message = "request validation failed"
	}
	return &Error{
		Code:    CodeValidationFailed,
		Message: message,
		Details: details,
		Status:  http.StatusBadRequest,
	}
}

// Unauthenticated returns a 401.
func Unauthenticated(message string) *Error {
	if message == "" {
		message = "authentication required"
	}
	return &Error{Code: CodeUnauthenticated, Message: message, Status: http.StatusUnauthorized}
}

// InvalidRefreshToken returns a 401 invalid_refresh_token (token refresh).
func InvalidRefreshToken(message string) *Error {
	if message == "" {
		message = "refresh token is invalid, expired or revoked"
	}
	return &Error{Code: CodeInvalidRefreshToken, Message: message, Status: http.StatusUnauthorized}
}

// Forbidden returns a 403.
func Forbidden(message string) *Error {
	if message == "" {
		message = "forbidden"
	}
	return &Error{Code: CodeForbidden, Message: message, Status: http.StatusForbidden}
}

// OriginNotAllowed returns a 403 origin_not_allowed (CSRF / CORS rejection).
func OriginNotAllowed(message string) *Error {
	if message == "" {
		message = "request origin is not allowed"
	}
	return &Error{Code: CodeOriginNotAllowed, Message: message, Status: http.StatusForbidden}
}

// MethodNotAllowed returns a 405 for a known path with an unsupported method.
func MethodNotAllowed() *Error {
	return &Error{Code: CodeMethodNotAllowed, Message: "method not allowed", Status: http.StatusMethodNotAllowed}
}

// NotFound returns a 404.
func NotFound(message string) *Error {
	if message == "" {
		message = "resource not found"
	}
	return &Error{Code: CodeNotFound, Message: message, Status: http.StatusNotFound}
}

// Conflict returns a 409.
func Conflict(message string) *Error {
	if message == "" {
		message = "resource conflict"
	}
	return &Error{Code: CodeConflict, Message: message, Status: http.StatusConflict}
}

// IdempotencyKeyReplay returns a 409 for an Idempotency-Key reused with a
// different request payload (spec §2.13, §7.2).
func IdempotencyKeyReplay(message string) *Error {
	if message == "" {
		message = "idempotency key already used for a different request"
	}
	return &Error{Code: CodeIdempotencyKeyReplay, Message: message, Status: http.StatusConflict}
}

// DependencyFailure returns a 502 for an upstream dependency failure (Razorpay,
// S3, …). The cause is for logging only (spec §6.1).
func DependencyFailure(message string, cause error) *Error {
	if message == "" {
		message = "upstream dependency failure"
	}
	return &Error{
		Code:    CodeDependencyFailure,
		Message: message,
		Status:  http.StatusBadGateway,
		Cause:   cause,
	}
}

// PayloadTooLarge returns a 413 for an upload exceeding the size limit.
func PayloadTooLarge(message string) *Error {
	if message == "" {
		message = "payload too large"
	}
	return &Error{Code: CodePayloadTooLarge, Message: message, Status: http.StatusRequestEntityTooLarge}
}

// UnsupportedMediaType returns a 415 for a disallowed upload content type.
func UnsupportedMediaType(message string) *Error {
	if message == "" {
		message = "unsupported media type"
	}
	return &Error{Code: CodeUnsupportedMediaType, Message: message, Status: http.StatusUnsupportedMediaType}
}

// RateLimited returns a 429. retryAfter, when positive, is surfaced as the
// Retry-After response header.
func RateLimited(message string, retryAfter time.Duration) *Error {
	if message == "" {
		message = "too many requests"
	}
	return &Error{
		Code:       CodeRateLimited,
		Message:    message,
		Status:     http.StatusTooManyRequests,
		RetryAfter: retryAfter,
	}
}

// Internal wraps an unexpected failure as a 500. The cause is for logging only.
func Internal(cause error) *Error {
	return &Error{
		Code:    CodeInternal,
		Message: "internal server error",
		Status:  http.StatusInternalServerError,
		Cause:   cause,
	}
}

// Map converts a repository or service error into an *Error. Pass through an
// existing *Error unchanged; map repo sentinels; everything else becomes 500.
func Map(err error) *Error {
	if err == nil {
		return nil
	}
	var api *Error
	if errors.As(err, &api) {
		return api
	}
	switch {
	case errors.Is(err, repo.ErrNotFound):
		return NotFound("")
	case errors.Is(err, repo.ErrConflict):
		return Conflict("")
	default:
		return Internal(err)
	}
}

// Is reports whether err is an *Error with the given code.
func Is(err error, code Code) bool {
	var api *Error
	return errors.As(err, &api) && api.Code == code
}

// StatusOf returns the HTTP status for err. Unknown errors are 500.
func StatusOf(err error) int {
	var api *Error
	if errors.As(err, &api) {
		return api.Status
	}
	return http.StatusInternalServerError
}

// BadJSON returns a validation_failed error for malformed JSON bodies.
func BadJSON(cause error) *Error {
	return &Error{
		Code:    CodeValidationFailed,
		Message: "invalid JSON request body",
		Status:  http.StatusBadRequest,
		Cause:   cause,
	}
}

// String returns a stable string form for logging.
func (c Code) String() string { return string(c) }

// ValidateStatus ensures every defined code has the spec-mandated HTTP status.
// Called from tests to guard the mapping table.
func expectedStatus(code Code) (int, bool) {
	switch code {
	case CodeValidationFailed:
		return http.StatusBadRequest, true
	case CodeUnauthenticated, CodeInvalidRefreshToken:
		return http.StatusUnauthorized, true
	case CodeForbidden, CodeOriginNotAllowed:
		return http.StatusForbidden, true
	case CodeNotFound:
		return http.StatusNotFound, true
	case CodeMethodNotAllowed:
		return http.StatusMethodNotAllowed, true
	case CodeConflict, CodeIdempotencyKeyReplay:
		return http.StatusConflict, true
	case CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge, true
	case CodeUnsupportedMediaType:
		return http.StatusUnsupportedMediaType, true
	case CodeRateLimited:
		return http.StatusTooManyRequests, true
	case CodeDependencyFailure:
		return http.StatusBadGateway, true
	case CodeInternal:
		return http.StatusInternalServerError, true
	default:
		return 0, false
	}
}

// AssertCodeStatus is a test helper that panics when mapping drifts from spec.
func AssertCodeStatus(code Code, status int) {
	want, ok := expectedStatus(code)
	if !ok {
		panic(fmt.Sprintf("unknown code %q", code))
	}
	if status != want {
		panic(fmt.Sprintf("code %q: got status %d, want %d", code, status, want))
	}
}
