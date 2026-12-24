package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/hacker14398/stampr-backend/internal/http/handlers"
	httpmw "github.com/hacker14398/stampr-backend/internal/http/middleware"
)

func ok(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

type envelope struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

func decodeEnvelope(t *testing.T, rr *httptest.ResponseRecorder) envelope {
	t.Helper()
	var e envelope
	if err := json.Unmarshal(rr.Body.Bytes(), &e); err != nil {
		t.Fatalf("decode envelope: %v (%q)", err, rr.Body.String())
	}
	return e
}

func TestRequestID(t *testing.T) {
	var seen string
	h := httpmw.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = handlers.RequestID(r)
	}))

	cases := map[string]bool{ // client value -> kept?
		"abc-123_DEF.45:6":             true,
		"short":                        false,
		strings.Repeat("a", 65):        false,
		"has space in it":              false,
		"<script>alert(1)</script>":    false,
		"line\r\nX-Injected: yes12345": false,
	}
	for in, keep := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Request-Id", in)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		got := rr.Header().Get("X-Request-Id")
		if got != seen {
			t.Errorf("%q: header %q != context %q", in, got, seen)
		}
		if keep && got != in {
			t.Errorf("%q: valid id replaced with %q", in, got)
		}
		if !keep && (got == in || !strings.HasPrefix(got, "req_") || !httpmw.ValidRequestID(got)) {
			t.Errorf("%q: invalid id not replaced (got %q)", in, got)
		}
	}
}

func TestResolveClientIP(t *testing.T) {
	trusted, err := httpmw.ParseTrustedProxies([]string{"10.0.0.0/8", "192.168.1.1"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		remote  string
		xff     string
		realIP  string
		trueCIP string
		want    string
	}{
		{"untrusted peer ignores all headers", "203.0.113.9:4000", "1.1.1.1", "2.2.2.2", "3.3.3.3", "203.0.113.9"},
		{"trusted peer, client appended by proxy", "10.0.0.2:80", "198.51.100.7", "", "", "198.51.100.7"},
		{"spoofed left-most entries are ignored", "10.0.0.2:80", "6.6.6.6, 198.51.100.7", "", "", "198.51.100.7"},
		{"multiple trusted hops are skipped", "10.0.0.2:80", "6.6.6.6, 198.51.100.7, 10.1.2.3, 192.168.1.1", "", "", "198.51.100.7"},
		{"all hops trusted -> left-most", "10.0.0.2:80", "10.9.9.9, 10.1.1.1", "", "", "10.9.9.9"},
		{"malformed hop -> last trusted", "10.0.0.2:80", "198.51.100.7, garbage", "", "", "10.0.0.2"},
		{"trusted peer, X-Real-IP fallback", "10.0.0.2:80", "", "198.51.100.8", "", "198.51.100.8"},
		{"True-Client-IP is never used", "10.0.0.2:80", "", "", "9.9.9.9", "10.0.0.2"},
		{"ipv6 peer", "[2001:db8::1]:443", "1.1.1.1", "", "", "2001:db8::1"},
		{"ipv4-mapped trusted peer", "[::ffff:10.0.0.2]:80", "198.51.100.7", "", "", "198.51.100.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remote
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if tc.trueCIP != "" {
				req.Header.Set("True-Client-IP", tc.trueCIP)
			}
			if got := httpmw.ResolveClientIP(req, trusted); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// Default (no TRUSTED_PROXY_CIDRS): forwarded headers are never believed.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("X-Real-IP", "1.2.3.4")
	if got := httpmw.ResolveClientIP(req, httpmw.TrustedProxies{}); got != "127.0.0.1" {
		t.Fatalf("empty trust list: got %q", got)
	}

	if _, err := httpmw.ParseTrustedProxies([]string{"not-a-cidr"}); err == nil {
		t.Fatal("expected an error for a bad CIDR")
	}
}

func TestRecovererWritesEnvelope(t *testing.T) {
	h := httpmw.RequestID(httpmw.Recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("secret internal detail")
	})))
	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	req.Header.Set("X-Request-Id", "req-test-12345")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rr.Code)
	}
	e := decodeEnvelope(t, rr)
	if e.Error.Code != "internal_error" || e.Error.RequestID != "req-test-12345" {
		t.Fatalf("envelope %+v", e)
	}
	if strings.Contains(rr.Body.String(), "secret internal detail") {
		t.Fatal("panic value leaked to the client")
	}
}

func TestRecovererReraisesAbortHandler(t *testing.T) {
	h := httpmw.Recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		if rec := recover(); rec != http.ErrAbortHandler { //nolint:errorlint // identity check
			t.Fatalf("recovered %v, want http.ErrAbortHandler", rec)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestSecurityHeaders(t *testing.T) {
	for _, hsts := range []bool{false, true} {
		rr := httptest.NewRecorder()
		httpmw.SecurityHeaders(hsts)(http.HandlerFunc(ok)).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
		h := rr.Header()
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" ||
			h.Get("Referrer-Policy") == "" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("hsts=%v: missing headers %v", hsts, h)
		}
		if got := h.Get("Strict-Transport-Security") != ""; got != hsts {
			t.Fatalf("hsts=%v but Strict-Transport-Security present=%v", hsts, got)
		}
	}
}

func TestHTMLPreviewCSP(t *testing.T) {
	h := httpmw.SecurityHeaders(false)(httpmw.HTMLPreviewCSP([]string{"https://stampr.in"})(http.HandlerFunc(ok)))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors https://stampr.in") || !strings.Contains(csp, "default-src 'none'") ||
		strings.Contains(csp, "script-src") {
		t.Fatalf("csp %q", csp)
	}
	if rr.Header().Get("X-Frame-Options") != "" {
		t.Fatal("X-Frame-Options would block the allowed frame ancestors")
	}
}

func TestNoStore(t *testing.T) {
	h := httpmw.NoStore(func(r *http.Request) bool { return r.URL.Path == "/public" })(http.HandlerFunc(ok))
	for path, want := range map[string]string{"/private": "no-store", "/public": ""} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rr.Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control %q, want %q", path, got, want)
		}
	}
}

func TestCORS(t *testing.T) {
	allowed := httpmw.NewOrigins([]string{"https://stampr.in", "http://localhost:3000/"})
	h := httpmw.CORS(allowed, func(r *http.Request) bool { return r.URL.Path == "/webhook" })(http.HandlerFunc(ok))

	t.Run("allowed simple request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", "http://localhost:3000")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		hd := rr.Header()
		if hd.Get("Access-Control-Allow-Origin") != "http://localhost:3000" || hd.Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("headers %v", hd)
		}
		if exp := hd.Get("Access-Control-Expose-Headers"); !strings.Contains(exp, "Retry-After") || !strings.Contains(exp, "X-Request-Id") {
			t.Fatalf("expose %q", exp)
		}
	})

	t.Run("allowed preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/x", nil)
		req.Header.Set("Origin", "https://stampr.in")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNoContent || !strings.Contains(rr.Header().Get("Access-Control-Allow-Methods"), "POST") ||
			!strings.Contains(rr.Header().Get("Access-Control-Allow-Headers"), "Idempotency-Key") {
			t.Fatalf("status %d headers %v", rr.Code, rr.Header())
		}
	})

	t.Run("disallowed preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/x", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden || decodeEnvelope(t, rr).Error.Code != "origin_not_allowed" {
			t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
		}
		if rr.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("ACAO set for a disallowed origin")
		}
	})

	t.Run("disallowed simple request gets no CORS headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", "https://evil.example")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if v := rr.Header().Get("Access-Control-Allow-Origin"); v != "" {
			t.Fatalf("ACAO %q", v)
		}
	})

	t.Run("never wildcard", func(t *testing.T) {
		wild := httpmw.CORS(httpmw.NewOrigins([]string{"*"}), nil)(http.HandlerFunc(ok))
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", "https://evil.example")
		rr := httptest.NewRecorder()
		wild.ServeHTTP(rr, req)
		if v := rr.Header().Get("Access-Control-Allow-Origin"); v != "" {
			t.Fatalf("ACAO %q", v)
		}
	})
}

func TestCSRF(t *testing.T) {
	allowed := httpmw.NewOrigins([]string{"https://stampr.in"})
	mk := func(dev bool) http.Handler {
		return httpmw.CSRF(httpmw.CSRFConfig{
			Allowed:            allowed,
			SessionCookie:      "user_session",
			AllowMissingOrigin: dev,
			Exempt:             func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/api/v1/webhooks/") },
		})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie("user_session"); err == nil {
				w.Header().Set("X-Saw-Cookie", "yes")
			}
			w.WriteHeader(http.StatusOK)
		}))
	}
	cookie := &http.Cookie{Name: "user_session", Value: "signed"}

	cases := []struct {
		name    string
		dev     bool
		method  string
		path    string
		headers map[string]string
		cookie  bool
		want    int
	}{
		{"cross-site POST with cookie", false, "POST", "/api/v1/me", map[string]string{"Origin": "https://evil.example"}, true, 403},
		{"cross-site login POST without cookie", false, "POST", "/api/v1/auth/login", map[string]string{"Origin": "https://evil.example"}, false, 403},
		{"null origin", false, "POST", "/api/v1/me", map[string]string{"Origin": "null"}, true, 403},
		{"allowed origin", false, "POST", "/api/v1/me", map[string]string{"Origin": "https://stampr.in"}, true, 200},
		{"allowed referer", false, "DELETE", "/api/v1/me", map[string]string{"Referer": "https://stampr.in/account?x=1"}, true, 200},
		{"evil referer", false, "PATCH", "/api/v1/me", map[string]string{"Referer": "https://evil.example/"}, true, 403},
		{"no headers with cookie outside dev", false, "POST", "/api/v1/me", nil, true, 403},
		{"no headers with cookie in dev", true, "POST", "/api/v1/me", nil, true, 200},
		{"no headers, no cookie (server-to-server)", false, "POST", "/api/v1/auth/login", nil, false, 200},
		{"GET is never checked", false, "GET", "/api/v1/me", map[string]string{"Origin": "https://evil.example"}, true, 200},
		{"webhook exempt", false, "POST", "/api/v1/webhooks/razorpay", map[string]string{"Origin": "https://evil.example"}, false, 200},
		{"bearer exempt", false, "POST", "/api/v1/me", map[string]string{"Origin": "https://evil.example", "Authorization": "Bearer tok"}, true, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if tc.cookie {
				req.AddCookie(cookie)
			}
			rr := httptest.NewRecorder()
			mk(tc.dev).ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", rr.Code, tc.want, rr.Body.String())
			}
			if tc.want == 403 && decodeEnvelope(t, rr).Error.Code != "origin_not_allowed" {
				t.Fatalf("body %s", rr.Body.String())
			}
			if tc.headers["Authorization"] != "" && rr.Header().Get("X-Saw-Cookie") != "" {
				t.Fatal("bearer request still carried the session cookie")
			}
		})
	}
}

func TestMaxBodyBytes(t *testing.T) {
	r := chi.NewRouter()
	r.Use(httpmw.MaxBodyBytes(16, func(r *http.Request) int64 {
		if r.URL.Path == "/upload" {
			return 64
		}
		return 0
	}))
	decode := func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if err := handlers.DecodeJSON(r, &v); err != nil {
			handlers.WriteError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	}
	r.Post("/json", decode)
	r.Post("/upload", decode)

	big := `{"k":"` + strings.Repeat("x", 40) + `"}`
	cases := []struct {
		name, path string
		chunked    bool
		want       int
	}{
		{"declared length over limit", "/json", false, http.StatusRequestEntityTooLarge},
		{"chunked body over limit", "/json", true, http.StatusRequestEntityTooLarge},
		{"upload route has its own limit", "/upload", false, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(big))
			if tc.chunked {
				req.ContentLength = -1
			}
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", rr.Code, tc.want, rr.Body.String())
			}
			if tc.want == http.StatusRequestEntityTooLarge && decodeEnvelope(t, rr).Error.Code != "payload_too_large" {
				t.Fatalf("body %s", rr.Body.String())
			}
		})
	}
}
