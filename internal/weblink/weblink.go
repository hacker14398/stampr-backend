// Package weblink builds the links to the web app that the backend puts in
// emails (Phase 1 contract §7). The base is WEB_BASE_URL, validated by
// internal/config.
package weblink

import (
	"net/url"
	"strings"
)

// Builder makes absolute web-app links from a base URL such as
// https://stampr.in (a path prefix is allowed; a trailing slash is ignored).
type Builder struct {
	base string
}

// New returns a Builder for base.
func New(base string) Builder {
	return Builder{base: strings.TrimRight(strings.TrimSpace(base), "/")}
}

// PasswordReset is the link in the forgot-password email:
// {base}/reset/confirm?token=<token>.
func (b Builder) PasswordReset(token string) string {
	return b.base + "/reset/confirm?token=" + url.QueryEscape(token)
}

// VerifyEmail is the link in the email-change verification email:
// {base}/verify-email?token=<token>. That page calls POST /me/email/verify.
func (b Builder) VerifyEmail(token string) string {
	return b.base + "/verify-email?token=" + url.QueryEscape(token)
}
