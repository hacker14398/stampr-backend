// Package msg91 implements sms.Provider against the MSG91 v5 HTTP API (spec §7.3).
package msg91

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/itachi47/stampr-backend/internal/notify/template"
	"github.com/itachi47/stampr-backend/internal/sms"
)

const defaultBaseURL = "https://control.msg91.com/api/v5"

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
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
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
	if phone == "" {
		return "", sms.ErrInvalidPhone
	}
	flowID, err := c.cfg.Registry.MSG91FlowID(key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", sms.ErrPermanent, err)
	}

	recipient := map[string]string{"mobiles": string(phone)}
	for k, v := range vars {
		recipient[k] = v
	}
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
	req.Header.Set("authkey", c.cfg.AuthKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", sms.ErrTransient, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("%w: read body: %w", sms.ErrTransient, err)
	}

	if resp.StatusCode >= 500 {
		return "", fmt.Errorf("%w: status %d", sms.ErrTransient, resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("%w: status %d body %s", sms.ErrPermanent, resp.StatusCode, string(raw))
	}

	var parsed flowResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("msg91: decode response: %w", err)
	}
	return sms.MessageID(parsed.RequestID), nil
}
