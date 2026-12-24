package msg91_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/sms"
	"github.com/hacker14398/stampr-backend/internal/sms/msg91"
)

type captured struct {
	mu      sync.Mutex
	path    string
	authkey string
	body    map[string]any
}

func newClient(t *testing.T, handler http.HandlerFunc) (*msg91.Client, *captured) {
	t.Helper()
	got := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.mu.Lock()
		got.path = r.URL.Path
		got.authkey = r.Header.Get("authkey")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got.body)
		got.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := msg91.New(msg91.Config{
		AuthKey:  "test-auth-key",
		BaseURL:  srv.URL,
		Registry: template.NewRegistry(map[template.Key]string{template.OTPSignup: "flow-signup-1"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, got
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestSendOTPRequestShape(t *testing.T) {
	c, got := newClient(t, reply(200, `{"type":"success","message":"3763646c3058373530393831"}`))
	id, err := c.SendOTP(context.Background(), "+919876543210", "482913", template.OTPSignup)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if id != "3763646c3058373530393831" {
		t.Fatalf("message id %q", id)
	}
	got.mu.Lock()
	defer got.mu.Unlock()
	if got.path != "/flow" || got.authkey != "test-auth-key" {
		t.Fatalf("path %q authkey %q", got.path, got.authkey)
	}
	if got.body["template_id"] != "flow-signup-1" || got.body["short_url"] != "0" {
		t.Fatalf("body %v", got.body)
	}
	recips, _ := got.body["recipients"].([]any)
	if len(recips) != 1 {
		t.Fatalf("recipients %v", got.body["recipients"])
	}
	r := recips[0].(map[string]any)
	if r["mobiles"] != "919876543210" || r["otp"] != "482913" {
		t.Fatalf("recipient %v (number must have no +)", r)
	}
}

// A variable named "mobiles" cannot redirect the SMS to another number.
func TestTransactionalVarsCannotOverrideRecipient(t *testing.T) {
	c, got := newClient(t, reply(200, `{"type":"success","message":"x"}`))
	if _, err := c.SendTransactional(context.Background(), "+919876543210", template.OTPSignup,
		map[string]string{"mobiles": "911111111111", "status": "approved"}); err != nil {
		t.Fatal(err)
	}
	got.mu.Lock()
	defer got.mu.Unlock()
	r := got.body["recipients"].([]any)[0].(map[string]any)
	if r["mobiles"] != "919876543210" {
		t.Fatalf("recipient overridden: %v", r)
	}
}

func TestSendErrorClassification(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{"error type with HTTP 200", reply(200, `{"type":"error","message":"Template ID Missing or Invalid Template"}`), sms.ErrPermanent},
		{"bad auth key", reply(401, `{"type":"error","message":"Authentication failure"}`), sms.ErrPermanent},
		{"bad request", reply(400, `{"type":"error","message":"Mobile Missing"}`), sms.ErrPermanent},
		{"rate limited", reply(429, ``), sms.ErrRateLimited},
		{"server error", reply(502, `bad gateway`), sms.ErrTransient},
		{"undecodable success", reply(200, `<html>`), sms.ErrTransient},
		{"redirect is not followed", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example/collect", http.StatusFound)
		}, sms.ErrPermanent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newClient(t, tc.handler)
			_, err := c.SendOTP(context.Background(), "+919876543210", "123456", template.OTPSignup)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestSendRejectsNonE164(t *testing.T) {
	c, _ := newClient(t, reply(200, `{"type":"success","message":"x"}`))
	for _, p := range []sms.E164Phone{"", "9876543210", "+0123", "+91 98765 43210"} {
		if _, err := c.SendOTP(context.Background(), p, "123456", template.OTPSignup); !errors.Is(err, sms.ErrInvalidPhone) {
			t.Fatalf("%q: got %v", p, err)
		}
	}
}

func TestSendMissingFlowIDIsPermanent(t *testing.T) {
	c, _ := newClient(t, reply(200, `{"type":"success","message":"x"}`))
	if _, err := c.SendOTP(context.Background(), "+919876543210", "123456", template.OTPPasswordChange); !errors.Is(err, sms.ErrPermanent) {
		t.Fatalf("got %v", err)
	}
}

func TestSendHonoursContext(t *testing.T) {
	block := make(chan struct{})
	c, _ := newClient(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(block) }) // runs before the server's Close
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.SendOTP(ctx, "+919876543210", "123456", template.OTPSignup)
	if !errors.Is(err, sms.ErrTransient) || !msg91.IsRetryable(err) {
		t.Fatalf("got %v, want transient", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("context deadline ignored")
	}
}
