package observability_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/hacker14398/stampr-backend/internal/observability"
)

type codedErr struct{ cause error }

func (e *codedErr) Error() string     { return "internal server error" }
func (e *codedErr) Unwrap() error     { return e.cause }
func (e *codedErr) ErrorCode() string { return "internal_error" }

func newRouter(buf *bytes.Buffer) http.Handler {
	log := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := chi.NewRouter()
	r.Use(chimw.RequestID, observability.RequestLogger(log, "/healthz"))
	r.Get("/things/{id}", func(w http.ResponseWriter, r *http.Request) {
		if chi.URLParam(r, "id") == "bad" {
			observability.RecordError(r.Context(), &codedErr{cause: fmt.Errorf("load thing: %w", errors.New("db down"))})
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fail") != "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad log line %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

// H8: every 5xx is logged at error level with the cause, the route pattern,
// the method and the request id.
func TestRequestLoggerLogs5xxWithCause(t *testing.T) {
	var buf bytes.Buffer
	h := newRouter(&buf)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/things/bad", nil))

	got := lines(t, &buf)
	if len(got) != 1 {
		t.Fatalf("want 1 log line, got %d: %s", len(got), buf.String())
	}
	l := got[0]
	want := map[string]any{
		"level":      "ERROR",
		"route":      "/things/{id}",
		"method":     "GET",
		"status":     float64(500),
		"error":      "internal server error",
		"cause":      "load thing: db down",
		"error_code": "internal_error",
	}
	for k, v := range want {
		if l[k] != v {
			t.Errorf("%s = %v, want %v", k, l[k], v)
		}
	}
	if id, _ := l["request_id"].(string); id == "" {
		t.Error("request_id missing")
	}
}

func TestRequestLoggerSuccessAndSkips(t *testing.T) {
	var buf bytes.Buffer
	h := newRouter(&buf)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/things/1", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz?fail=1", nil))

	got := lines(t, &buf)
	if len(got) != 2 {
		t.Fatalf("want 2 log lines (ok request + failing probe), got %d: %s", len(got), buf.String())
	}
	if got[0]["level"] != "INFO" || got[0]["error"] != nil {
		t.Errorf("success line: %v", got[0])
	}
	if got[1]["level"] != "ERROR" || got[1]["route"] != "/healthz" || got[1]["error"] == nil {
		t.Errorf("failing probe line: %v", got[1])
	}
}
