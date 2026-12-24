package session_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
)

func testStore(t *testing.T) (*session.Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store := session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", false, time.Hour),
	})
	return store, mr
}

func TestStoreCreateGetDelete(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	accountID := uuid.New()
	w := httptest.NewRecorder()

	sess, err := store.Create(ctx, w, accountID, "127.0.0.1:1234", "test-agent")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if sess.AccountID != accountID {
		t.Fatalf("account: %v", sess.AccountID)
	}

	loaded, err := store.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if loaded.ID != sess.ID {
		t.Fatalf("loaded: %+v", loaded)
	}

	w2 := httptest.NewRecorder()
	if err := store.Delete(ctx, sess.ID, w2); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Get(ctx, sess.ID); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("expected not found after delete: %v", err)
	}
}

func TestStoreDeleteAllForAccount(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	accountID := uuid.New()

	s1, err := store.Create(ctx, httptest.NewRecorder(), accountID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := store.Create(ctx, httptest.NewRecorder(), accountID, "", "")
	if err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteAllForAccount(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, s1.ID); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("s1: %v", err)
	}
	if _, err := store.Get(ctx, s2.ID); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("s2: %v", err)
	}
}

func TestStoreRefresh(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	sess, err := store.Create(ctx, httptest.NewRecorder(), uuid.New(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	before := sess.LastSeenAt
	time.Sleep(5 * time.Millisecond)
	if err := store.Refresh(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if !sess.LastSeenAt.After(before) {
		t.Fatal("last_seen_at not updated")
	}
}

// M3: a logout that lands while a request is between Get and Refresh must not
// be undone by that request's sliding refresh.
func TestRefreshDoesNotResurrectRevokedSession(t *testing.T) {
	store, mr := testStore(t)
	ctx := context.Background()
	accountID := uuid.New()
	sess, err := store.Create(ctx, httptest.NewRecorder(), accountID, "", "")
	if err != nil {
		t.Fatal(err)
	}

	inFlight, err := store.Get(ctx, sess.ID) // request A loads the session
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, sess.ID, httptest.NewRecorder()); err != nil { // request B logs out
		t.Fatal(err)
	}
	if err := store.Refresh(ctx, inFlight); !errors.Is(err, session.ErrNotFound) { // request A refreshes
		t.Fatalf("refresh of revoked session: got %v, want ErrNotFound", err)
	}

	if _, err := store.Get(ctx, sess.ID); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("session came back: %v", err)
	}
	if mr.Exists("session:user:" + sess.ID) {
		t.Fatal("session key recreated")
	}
	if members, _ := mr.Members("session:user:account:" + accountID.String()); len(members) != 0 {
		t.Fatalf("account index repopulated: %v", members)
	}
}

func TestRefreshAfterDeleteAllForAccount(t *testing.T) {
	store, _ := testStore(t)
	ctx := context.Background()
	accountID := uuid.New()
	sess, err := store.Create(ctx, httptest.NewRecorder(), accountID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	inFlight, _ := store.Get(ctx, sess.ID)
	if err := store.DeleteAllForAccount(ctx, accountID); err != nil { // password reset
		t.Fatal(err)
	}
	if err := store.Refresh(ctx, inFlight); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if _, err := store.Get(ctx, sess.ID); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("session came back: %v", err)
	}
}

func TestRefreshExtendsTTL(t *testing.T) {
	store, mr := testStore(t)
	ctx := context.Background()
	sess, err := store.Create(ctx, httptest.NewRecorder(), uuid.New(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	mr.FastForward(50 * time.Minute)
	if err := store.Refresh(ctx, sess); err != nil {
		t.Fatal(err)
	}
	mr.FastForward(50 * time.Minute) // 100 min after create, 50 after refresh
	if _, err := store.Get(ctx, sess.ID); err != nil {
		t.Fatalf("sliding refresh did not extend the TTL: %v", err)
	}
}
