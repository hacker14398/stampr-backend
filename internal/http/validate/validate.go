// Package validate wraps go-playground/validator for handler-boundary struct checks.
package validate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/go-playground/validator/v10"

	"github.com/hacker14398/stampr-backend/internal/http/apierr"
)

var e164Pattern = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

func init() {
	_ = Validator.RegisterValidation("e164", validateE164)
}

func validateE164(fl validator.FieldLevel) bool {
	return e164Pattern.MatchString(fl.Field().String())
}

// Validator is the shared struct-tag validator instance.
var Validator = validator.New(validator.WithRequiredStructEnabled())

// Struct validates s and returns an *apierr.Error when validation fails.
func Struct(s any) error {
	if err := Validator.Struct(s); err != nil {
		return toAPIErr(err)
	}
	return nil
}

func toAPIErr(err error) *apierr.Error {
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		details := make([]apierr.FieldDetail, len(ve))
		for i, fe := range ve {
			details[i] = apierr.FieldDetail{
				Field: jsonFieldName(fe),
				Issue: issueForTag(fe),
			}
		}
		return apierr.ValidationFailed("request validation failed", details)
	}
	return apierr.ValidationFailed("request validation failed", nil)
}

// jsonFieldName returns a JSON-style field name for error details.
func jsonFieldName(fe validator.FieldError) string {
	name := fe.Field()
	if name == "" {
		return name
	}
	runes := []rune(name)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

func issueForTag(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "email":
		return "must be a valid email address"
	case "min":
		return fmt.Sprintf("must be at least %s characters", fe.Param())
	case "max":
		return fmt.Sprintf("must be at most %s characters", fe.Param())
	case "oneof":
		return fmt.Sprintf("must be one of: %s", strings.ReplaceAll(fe.Param(), " ", ", "))
	case "e164":
		return "must be a valid E.164 phone number (e.g. +919876543210)"
	case "len":
		return fmt.Sprintf("must be exactly %s characters", fe.Param())
	case "numeric":
		return "must contain digits only"
	default:
		return fmt.Sprintf("failed %q validation", fe.Tag())
	}
}
