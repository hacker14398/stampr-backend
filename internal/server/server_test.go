package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hacker14398/stampr-backend/internal/config"
	authhandler "github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
	"github.com/hacker14398/stampr-backend/internal/server"
)

func newServer(t *testing.T, env string) http.Handler {
	t.Helper()
	cfg := &config.Config{
		Env:                env,
		SessionCookieName:  "user_session",
		CORSAllowedOrigins: []string{"https://stampr.in"},
		MaxUploadBytes:     10 << 20,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	auth := authhandler.NewHandler(authhandler.Deps{})
	return server.New(cfg, log, nil, nil, nil, auth, nil, nil, nil, nil, nil, nil, nil).Handler()
}

func do(h http.Handler, method, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func errorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an error envelope: %q", rr.Body.String())
	}
	if e.Error.RequestID == "" || e.Error.RequestID != rr.Header().Get("X-Request-Id") {
		t.Fatalf("request id %q vs header %q", e.Error.RequestID, rr.Header().Get("X-Request-Id"))
	}
	return e.Error.Code
}

func TestServesOpenAPI(t *testing.T) {
	rr := do(newServer(t, "development"), http.MethodGet, "/openapi.yaml", nil, nil)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "application/yaml") {
		t.Fatalf("status %d type %q", rr.Code, rr.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(rr.Body.String(), "openapi:") || !strings.Contains(rr.Body.String(), "/auth/otp/resend") {
		t.Fatal("body is not the API contract")
	}
}

func TestUnknownRouteEnvelopeAndHeaders(t *testing.T) {
	for _, env := range []string{"development", "production"} {
		rr := do(newServer(t, env), http.MethodGet, "/api/v1/nope", nil, nil)
		if rr.Code != http.StatusNotFound || errorCode(t, rr) != "not_found" {
			t.Fatalf("%s: status %d body %s", env, rr.Code, rr.Body.String())
		}
		h := rr.Header()
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: headers %v", env, h)
		}
		if hsts := h.Get("Strict-Transport-Security") != ""; hsts != (env == "production") {
			t.Fatalf("%s: HSTS present=%v", env, hsts)
		}
	}
}

func TestMethodNotAllowedEnvelope(t *testing.T) {
	rr := do(newServer(t, "development"), http.MethodGet, "/api/v1/auth/login", nil, nil)
	if rr.Code != http.StatusMethodNotAllowed || errorCode(t, rr) != "method_not_allowed" {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestCatalogueIsCacheable(t *testing.T) {
	rr := do(newServer(t, "development"), http.MethodGet, "/api/v1/destinations", nil, nil)
	if rr.Header().Get("Cache-Control") == "no-store" {
		t.Fatal("public catalogue marked no-store")
	}
}

func TestCrossSiteWriteRefused(t *testing.T) {
	h := newServer(t, "production")
	rr := do(h, http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{}`), map[string]string{"Origin": "https://evil.example"})
	if rr.Code != http.StatusForbidden || errorCode(t, rr) != "origin_not_allowed" {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}

	// The webhook is exempt: with no payments handler mounted it is a plain 404,
	// not a CSRF 403.
	rr = do(h, http.MethodPost, "/api/v1/webhooks/razorpay", strings.NewReader(`{}`), map[string]string{"Origin": "https://evil.example"})
	if rr.Code != http.StatusNotFound {
		t.Fatalf("webhook: status %d", rr.Code)
	}
}

func TestPreflight(t *testing.T) {
	h := newServer(t, "production")
	rr := do(h, http.MethodOptions, "/api/v1/auth/login", nil, map[string]string{
		"Origin": "https://stampr.in", "Access-Control-Request-Method": "POST",
	})
	if rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Origin") != "https://stampr.in" ||
		rr.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("status %d headers %v", rr.Code, rr.Header())
	}
	// Phase 1: the login-mode header may be sent by the Expo web build.
	if !strings.Contains(rr.Header().Get("Access-Control-Allow-Headers"), "X-Stampr-Client") {
		t.Fatalf("allow-headers %q", rr.Header().Get("Access-Control-Allow-Headers"))
	}
}

// The refresh route is mounted and validates its body before anything else.
func TestTokenRefreshRouteMounted(t *testing.T) {
	rr := do(newServer(t, "production"), http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader(`{}`), nil)
	if rr.Code != http.StatusBadRequest || errorCode(t, rr) != "validation_failed" {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestJSONBodyLimit(t *testing.T) {
	big := `{"email":"` + strings.Repeat("a", 2<<20) + `@example.com","password":"x"}`
	rr := do(newServer(t, "development"), http.MethodPost, "/api/v1/auth/login", strings.NewReader(big), nil)
	if rr.Code != http.StatusRequestEntityTooLarge || errorCode(t, rr) != "payload_too_large" {
		t.Fatalf("status %d body %.200s", rr.Code, rr.Body.String())
	}
}

func TestClientRequestIDIsValidated(t *testing.T) {
	h := newServer(t, "development")
	rr := do(h, http.MethodGet, "/healthz", nil, map[string]string{"X-Request-Id": "client-supplied-01"})
	if got := rr.Header().Get("X-Request-Id"); got != "client-supplied-01" {
		t.Fatalf("valid id not echoed: %q", got)
	}
	rr = do(h, http.MethodGet, "/healthz", nil, map[string]string{"X-Request-Id": "<bad id>"})
	if got := rr.Header().Get("X-Request-Id"); got == "<bad id>" || !strings.HasPrefix(got, "req_") {
		t.Fatalf("invalid id not replaced: %q", got)
	}
}

// Multipart upload routes get MAX_UPLOAD_BYTES (+1 MiB framing) instead of the
// 1 MiB JSON cap. With no documents handler mounted, a 2 MiB upload reaches
// routing (404) instead of being cut off (413).
func TestUploadRoutesGetTheUploadLimit(t *testing.T) {
	h := newServer(t, "development")
	body := strings.Repeat("a", 2<<20)
	for path, want := range map[string]int{
		"/api/v1/applications/7d8e6a0e-0000-4000-8000-000000000001/documents":   http.StatusNotFound,
		"/api/v1/me/applicants/7d8e6a0e-0000-4000-8000-000000000001/documents/": http.StatusNotFound,
		"/api/v1/applications/7d8e6a0e-0000-4000-8000-000000000001/other":       http.StatusRequestEntityTooLarge,
	} {
		rr := do(h, http.MethodPost, path, strings.NewReader(body), nil)
		if rr.Code != want {
			t.Errorf("%s: status %d, want %d", path, rr.Code, want)
		}
	}
}
