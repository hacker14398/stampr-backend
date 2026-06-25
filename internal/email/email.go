// Package email defines the outbound email contract (ADR-005 / spec §7).
//
// Callers depend only on Provider. Concrete vendors (SES, …) live in
// subpackages and are selected at startup in internal/wiring — never imported
// from handlers or domain services. The fake provider logs messages locally.
package email

import (
	"context"
	"errors"
)

// Address is an email recipient or sender address.
type Address string

// Message is a transactional email. v1 is plain text; an HTML field can be
// added when templated mail lands.
type Message struct {
	Subject string
	Text    string
}

// Provider sends transactional email. Implementations must honour ctx
// cancellation.
type Provider interface {
	Send(ctx context.Context, from, to Address, msg Message) error
}

// Sentinel errors callers can branch on.
var (
	ErrInvalidAddress = errors.New("invalid email address")
	ErrPermanent      = errors.New("permanent provider failure")
	ErrTransient      = errors.New("transient provider failure")
)
