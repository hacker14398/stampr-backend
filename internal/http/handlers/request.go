// Package handlers provides shared HTTP handler utilities: request decoding,
// validation, and error writing. Feature handlers live in subpackages as they
// are added (e.g. handlers/auth).
package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/response"
	"github.com/hacker14398/stampr-backend/internal/http/validate"
	"github.com/hacker14398/stampr-backend/internal/observability"
)

// RequestID returns the chi request ID for the current request.
func RequestID(r *http.Request) string {
	return middleware.GetReqID(r.Context())
}

// WriteError writes the canonical error envelope, including request_id, and
// records the error so the request logger can log a 5xx with its cause.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	mapped := apierr.Map(err)
	observability.RecordError(r.Context(), mapped)
	response.WriteError(w, RequestID(r), mapped)
}

// WriteAPIError writes a pre-built *apierr.Error without remapping.
func WriteAPIError(w http.ResponseWriter, r *http.Request, err *apierr.Error) {
	observability.RecordError(r.Context(), err)
	response.WriteError(w, RequestID(r), err)
}

// DecodeJSON decodes the request body into dst. Returns *apierr.Error on failure.
func DecodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return apierr.BadJSON(io.EOF)
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return apierr.PayloadTooLarge(fmt.Sprintf("request body exceeds %d bytes", tooBig.Limit))
		}
		return apierr.BadJSON(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apierr.ValidationFailed("request body must contain a single JSON object", nil)
	}
	return nil
}

// DecodeAndValidate decodes JSON then runs struct-tag validation on dst.
func DecodeAndValidate(r *http.Request, dst any) error {
	if err := DecodeJSON(r, dst); err != nil {
		return err
	}
	return validate.Struct(dst)
}
