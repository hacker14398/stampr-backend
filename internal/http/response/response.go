// Package response writes JSON success and error bodies for HTTP handlers.
package response

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
)

// ErrorBody is the canonical 4xx/5xx envelope (spec §6.1 / openapi.yaml).
type ErrorBody struct {
	Error ErrorPayload `json:"error"`
}

// ErrorPayload is the inner error object.
type ErrorPayload struct {
	Code      string               `json:"code"`
	Message   string               `json:"message"`
	Details   []apierr.FieldDetail `json:"details,omitempty"`
	RequestID string               `json:"request_id,omitempty"`
}

// WriteJSON sets Content-Type and writes a success response.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError writes the standard error envelope for an *apierr.Error.
// requestID is echoed in the body and should match X-Request-Id on the response.
func WriteError(w http.ResponseWriter, requestID string, err *apierr.Error) {
	if err == nil {
		err = apierr.Internal(nil)
	}
	apierr.AssertCodeStatus(err.Code, err.Status)

	// Retry-After must be set before the status line is written.
	if err.RetryAfter > 0 {
		secs := int(math.Ceil(err.RetryAfter.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}

	payload := ErrorBody{
		Error: ErrorPayload{
			Code:      string(err.Code),
			Message:   err.Message,
			Details:   err.Details,
			RequestID: requestID,
		},
	}
	WriteJSON(w, err.Status, payload)
}

// WriteMappedError maps any error through apierr.Map and writes the envelope.
func WriteMappedError(w http.ResponseWriter, requestID string, err error) {
	WriteError(w, requestID, apierr.Map(err))
}
