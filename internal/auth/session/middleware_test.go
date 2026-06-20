package session_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/itachi47/stampr-backend/internal/auth/session"
)

func TestRequireAuth(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store := session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", false, time.Hour),
	})

	accountID := uuid.New()
	w := httptest.NewRecorder()
	sess, err := store.Create(context.Background(), w, accountID, "", "")
	if err != nil {
		t.Fatal(err)
	}

	var gotAccount uuid.UUID
	handler := session.RequireAuth(store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := session.AccountIDFromContext(r.Context())
		if !ok {
			t.Fatal("missing account in context")
		}
		gotAccount = id
	}))

	// No cookie → 401
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rr.Code)
	}

	// Valid cookie → 200
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range w.Result().Cookies() {
		req2.AddCookie(c)
	}
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("status: %d body %s", rr2.Code, rr2.Body.String())
	}
	if gotAccount != accountID {
		t.Fatalf("account: %v", gotAccount)
	}
	_ = sess
}

func TestClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "[::1]:53038"
	if got := session.ClientIP(req); got != "::1" {
		t.Fatalf("got %q, want ::1", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "127.0.0.1:8080"
	if got := session.ClientIP(req2); got != "127.0.0.1" {
		t.Fatalf("got %q, want 127.0.0.1", got)
	}
}
