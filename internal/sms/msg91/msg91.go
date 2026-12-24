// Package msg91 implements sms.Provider against the MSG91 v5 flow API (spec §7.3):
//
//	POST https://control.msg91.com/api/v5/flow
//	authkey: <MSG91_AUTH_KEY>
//	{"template_id": "<flow id>", "short_url": "0",
//	 "recipients": [{"mobiles": "919876543210", "otp": "123456"}]}
//
// MSG91 wants the number with its country code and no "+". It answers
// {"type": "success", "message": "<request id>"} on success and
// {"type": "error", "message": "..."} on failure, sometimes with HTTP 200, so
// the type field is checked, not just the status.
package msg91

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/sms"
)

const defaultBaseURL = "https://control.msg91.com/api/v5"

// DefaultTimeout bounds one MSG91 call. OTP sends run inside the signup
// request, so a slow gateway must not hold it for long.
const DefaultTimeout = 10 * time.Second

var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// Config holds MSG91 credentials and the template registry.
type Config struct {
	AuthKey    string
	SenderID   string
	Registry   *template.Registry
	HTTPClient *http.Client
	BaseURL    string
}

// Client is the MSG91 SMS adapter.
type Client struct {
	cfg    Config
	client *http.Client
}

// New validates config and returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.AuthKey == "" {
		return nil, fmt.Errorf("msg91: auth key required")
	}
	if cfg.Registry == nil {
		cfg.Registry = template.NewRegistry(nil)
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{
			Timeout: DefaultTimeout,
			// Never follow a redirect: Go would forward the authkey header
			// to wherever it points.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	return &Client{cfg: cfg, client: cfg.HTTPClient}, nil
}

func (c *Client) SendOTP(ctx context.Context, phone sms.E164Phone, code string, key template.Key) (sms.MessageID, error) {
	vars := map[string]string{"otp": code}
	return c.send(ctx, phone, key, vars)
}

func (c *Client) SendTransactional(ctx context.Context, phone sms.E164Phone, key template.Key, vars map[string]string) (sms.MessageID, error) {
	return c.send(ctx, phone, key, vars)
}

func (c *Client) send(ctx context.Context, phone sms.E164Phone, key template.Key, vars map[string]string) (sms.MessageID, error) {
	if !e164.MatchString(string(phone)) {
		return "", sms.ErrInvalidPhone
	}
	flowID, err := c.cfg.Registry.MSG91FlowID(key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", sms.ErrPermanent, err)
	}

	recipient := make(map[string]string, len(vars)+1)
	for k, v := range vars {
		recipient[k] = v
	}
	recipient["mobiles"] = strings.TrimPrefix(string(phone), "+") // set last: a variable cannot override it
	body := map[string]any{
		"template_id": flowID,
		"short_url":   "0",
		"recipients":  []map[string]string{recipient},
	}
	return c.postFlow(ctx, body)
}

type flowResponse struct {
	Type      string `json:"type"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func (c *Client) postFlow(ctx context.Context, body map[string]any) (sms.MessageID, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("msg91: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/flow", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("msg91: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("authkey", c.cfg.AuthKey)

	resp, err := c.client.Do(req)
	if err != nil {
		// Network failure, the client timeout, or the caller's context.
		return "", fmt.Errorf("%w: msg91: %w", sms.ErrTransient, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("%w: msg91: read body: %w", sms.ErrTransient, err)
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", fmt.Errorf("%w: msg91: status 429", sms.ErrRateLimited)
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return "", fmt.Errorf("%w: msg91: status %d", sms.ErrTransient, resp.StatusCode)
	case resp.StatusCode >= 300:
		// 3xx (not followed), 401/403 (bad auth key), 400 (bad template or
		// number): retrying will not help.
		return "", fmt.Errorf("%w: msg91: status %d: %s", sms.ErrPermanent, resp.StatusCode, snippet(raw))
	}

	var parsed flowResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("%w: msg91: undecodable response: %w", sms.ErrTransient, err)
	}
	if !strings.EqualFold(parsed.Type, "success") {
		return "", fmt.Errorf("%w: msg91: %s", sms.ErrPermanent, snippet([]byte(parsed.Message)))
	}
	id := parsed.RequestID
	if id == "" {
		id = parsed.Message // the flow API returns the request id as "message"
	}
	return sms.MessageID(id), nil
}

// snippet keeps provider error text short in logs and error values.
func snippet(b []byte) string {
	const maxLen = 200
	s := strings.TrimSpace(string(b))
	if len(s) > maxLen {
		s = s[:maxLen] + "…"
	}
	return s
}

// IsRetryable reports whether a send error may succeed on retry.
func IsRetryable(err error) bool {
	return errors.Is(err, sms.ErrTransient) || errors.Is(err, sms.ErrRateLimited)
}
