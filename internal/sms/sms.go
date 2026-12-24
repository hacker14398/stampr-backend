// Package sms defines the outbound SMS contract (ADR-005 / spec §7.1).
//
// Callers depend only on Provider. Concrete vendors (MSG91, Twilio, …) live in
// subpackages and are selected at startup in internal/wiring — never imported
// from handlers or domain services.
package sms

import (
	"context"
	"errors"

	"github.com/hacker14398/stampr-backend/internal/notify/template"
)

// E164Phone is a phone number in E.164 format (e.g. +919876543210).
type E164Phone string

// MessageID is the provider's reference for a sent message (may be empty for
// some flows).
type MessageID string

// Provider sends OTP and transactional SMS. Implementations must honour ctx
// cancellation and enforce per-recipient rate limits internally where required.
// All sends reference a logical template.Key from internal/notify/template.
type Provider interface {
	// SendOTP delivers a one-time code using the template for the OTP use-case.
	SendOTP(ctx context.Context, phone E164Phone, code string, key template.Key) (MessageID, error)
	// SendTransactional delivers a templated non-OTP message.
	SendTransactional(ctx context.Context, phone E164Phone, key template.Key, vars map[string]string) (MessageID, error)
}

// Sentinel errors callers and the OTP service can branch on.
var (
	ErrInvalidPhone = errors.New("invalid phone number")
	ErrRateLimited  = errors.New("provider rate limited")
	ErrPermanent    = errors.New("permanent provider failure")
	ErrTransient    = errors.New("transient provider failure")
)
