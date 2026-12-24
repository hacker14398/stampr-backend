package session_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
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

// fakeBearer accepts one access token.
type fakeBearer struct {
	token     string
	accountID uuid.UUID
	err       error
}

func (f fakeBearer) Authenticate(_ context.Context, tok string) (*session.Session, error) {
	if f.err != nil {
		return nil, f.err
	}
	if tok != f.token {
		return nil, session.ErrNotFound
	}
	return &session.Session{ID: "tl_login", AccountID: f.accountID}, nil
}

func TestRequireAuthAcceptsBearer(t *testing.T) {
	store, _ := testStore(t)
	bearerAccount := uuid.New()
	store.WithBearer(fakeBearer{token: "sat_good", accountID: bearerAccount})

	cookieAccount := uuid.New()
	cw := httptest.NewRecorder()
	if _, err := store.Create(context.Background(), cw, cookieAccount, "", ""); err != nil {
		t.Fatal(err)
	}

	var got *session.Session
	handler := session.RequireAuth(store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = session.FromContext(r.Context())
	}))
	call := func(auth string, withCookie bool) int {
		got = nil
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if withCookie {
			for _, c := range cw.Result().Cookies() {
				req.AddCookie(c)
			}
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := call("Bearer sat_good", false); code != http.StatusOK || got.AccountID != bearerAccount || !got.IsBearer() || got.ID != "tl_login" {
		t.Fatalf("bearer: %d %+v", code, got)
	}
	if code := call("bearer   sat_good  ", false); code != http.StatusOK || !got.IsBearer() {
		t.Fatalf("case-insensitive scheme: %d", code)
	}
	if code := call("Bearer sat_bad", false); code != http.StatusUnauthorized {
		t.Fatalf("bad bearer: %d", code)
	}
	// A bad bearer token never falls back to a valid cookie.
	if code := call("Bearer sat_bad", true); code != http.StatusUnauthorized {
		t.Fatalf("bad bearer with cookie: %d", code)
	}
	// Cookie alone still works and is marked as a cookie login.
	if code := call("", true); code != http.StatusOK || got.AccountID != cookieAccount || got.Mode != session.ModeCookie {
		t.Fatalf("cookie: %d %+v", code, got)
	}
	// "Bearer" with no token is not a bearer request (CSRF does not drop
	// cookies for it either), so the cookie decides.
	if code := call("Bearer ", true); code != http.StatusOK || got.Mode != session.ModeCookie {
		t.Fatalf("empty bearer with cookie: %d", code)
	}
}

func TestRequireAuthBearerWithoutAuthenticator(t *testing.T) {
	store, _ := testStore(t) // no WithBearer
	handler := session.RequireAuth(store)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler reached")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer sat_x")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rr.Code)
	}
}

// A Redis failure while checking a bearer token is a 500, not a 401: a 401
// would make the app throw away a good token.
func TestRequireAuthBearerInfraErrorIs500(t *testing.T) {
	store, _ := testStore(t)
	store.WithBearer(fakeBearer{err: errors.New("redis: connection refused")})
	handler := session.RequireAuth(store)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler reached")
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer sat_x")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rr.Code)
	}
}

func TestLoadAttachesBearerSession(t *testing.T) {
	store, _ := testStore(t)
	acct := uuid.New()
	store.WithBearer(fakeBearer{token: "sat_good", accountID: acct})
	var got uuid.UUID
	handler := session.Load(store)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, _ = session.AccountIDFromContext(r.Context())
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer sat_good")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if got != acct {
		t.Fatalf("account %v", got)
	}
}

type recordingRevoker struct {
	all, others []string
	err         error
}

func (r *recordingRevoker) DeleteAllForAccount(_ context.Context, id uuid.UUID) error {
	r.all = append(r.all, id.String())
	return r.err
}

func (r *recordingRevoker) DeleteOthersForAccount(_ context.Context, id uuid.UUID, keep string) error {
	r.others = append(r.others, id.String()+"|"+keep)
	return r.err
}

func TestRevokersFanOutAndJoinErrors(t *testing.T) {
	failing := &recordingRevoker{err: errors.New("redis down")}
	ok := &recordingRevoker{}
	rs := session.Revokers{failing, ok}
	id := uuid.New()

	if err := rs.DeleteAllForAccount(context.Background(), id); err == nil || !strings.Contains(err.Error(), "redis down") {
		t.Fatalf("error not reported: %v", err)
	}
	if len(ok.all) != 1 {
		t.Fatal("second store skipped after the first failed")
	}
	if err := rs.DeleteOthersForAccount(context.Background(), id, "keep"); err == nil {
		t.Fatal("error not reported")
	}
	if len(ok.others) != 1 || ok.others[0] != id.String()+"|keep" {
		t.Fatalf("others: %v", ok.others)
	}
	if err := (session.Revokers{ok}).DeleteAllForAccount(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}
