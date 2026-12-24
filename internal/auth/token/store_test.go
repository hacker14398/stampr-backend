package token_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/auth/token"
)

func newStore(t *testing.T) (*token.Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return token.NewStore(rdb, token.Config{}), mr
}

func mustIssue(t *testing.T, s *token.Store, accountID uuid.UUID) *token.Pair {
	t.Helper()
	p, err := s.Issue(context.Background(), accountID, "203.0.113.7", "StamprApp/1.0 (iOS)")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return p
}

func authOK(t *testing.T, s *token.Store, access string, want *token.Pair) {
	t.Helper()
	sess, err := s.Authenticate(context.Background(), access)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if sess.AccountID != want.AccountID || sess.ID != want.LoginID || sess.Mode != session.ModeBearer {
		t.Fatalf("session %+v, want account %s login %s", sess, want.AccountID, want.LoginID)
	}
}

func authRejected(t *testing.T, s *token.Store, access string) {
	t.Helper()
	if _, err := s.Authenticate(context.Background(), access); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("authenticate: got %v, want session.ErrNotFound", err)
	}
}

func TestIssueAndAuthenticate(t *testing.T) {
	s, _ := newStore(t)
	acct := uuid.New()
	p := mustIssue(t, s, acct)

	if p.ExpiresIn != 15*time.Minute || p.AccessToken == p.RefreshToken {
		t.Fatalf("pair %+v", p)
	}
	if !strings.HasPrefix(p.AccessToken, "sat_") || !strings.HasPrefix(p.RefreshToken, "srt_") || !strings.HasPrefix(p.LoginID, "tl_") {
		t.Fatalf("unexpected token shapes: %q %q %q", p.AccessToken, p.RefreshToken, p.LoginID)
	}
	authOK(t, s, p.AccessToken, p)

	sess, _ := s.Authenticate(context.Background(), p.AccessToken)
	if sess.IPAddress != "203.0.113.7" || sess.UserAgent != "StamprApp/1.0 (iOS)" || sess.CreatedAt.IsZero() {
		t.Fatalf("login metadata %+v", sess)
	}

	// Two logins of the same account are independent.
	q := mustIssue(t, s, acct)
	if q.LoginID == p.LoginID || q.AccessToken == p.AccessToken {
		t.Fatal("second login reused ids")
	}
}

func TestAuthenticateRejectsWrongTokens(t *testing.T) {
	s, _ := newStore(t)
	p := mustIssue(t, s, uuid.New())
	for _, bad := range []string{
		"",
		"garbage",
		p.RefreshToken, // a refresh token is not an access token
		"sat_" + strings.Repeat("A", 43),
		p.AccessToken + "x",
		p.LoginID,
	} {
		authRejected(t, s, bad)
	}
}

// Only hashes are stored: no raw token appears in any key or value.
func TestStoresOnlyTokenHashes(t *testing.T) {
	s, mr := newStore(t)
	p := mustIssue(t, s, uuid.New())
	next, err := s.Refresh(context.Background(), p.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{p.AccessToken, p.RefreshToken, next.AccessToken, next.RefreshToken}
	strip := func(tok string) string { return tok[4:] } // without the sat_/srt_ prefix
	for _, key := range mr.Keys() {
		var values []string
		switch mr.Type(key) {
		case "hash":
			fields, _ := mr.HKeys(key)
			for _, f := range fields {
				values = append(values, f, mr.HGet(key, f))
			}
		case "set":
			values, _ = mr.Members(key)
		}
		for _, tok := range secrets {
			for _, v := range append(values, key) {
				if strings.Contains(v, strip(tok)) {
					t.Fatalf("raw token stored in %q", key)
				}
			}
		}
	}
}

func TestAccessTokenExpiresAfter15Minutes(t *testing.T) {
	s, mr := newStore(t)
	p := mustIssue(t, s, uuid.New())
	mr.FastForward(14 * time.Minute)
	authOK(t, s, p.AccessToken, p)
	mr.FastForward(2 * time.Minute)
	authRejected(t, s, p.AccessToken)

	// The refresh token still works and yields a working access token.
	next, err := s.Refresh(context.Background(), p.RefreshToken)
	if err != nil {
		t.Fatalf("refresh after access expiry: %v", err)
	}
	authOK(t, s, next.AccessToken, next)
}

func TestRefreshRotates(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	p := mustIssue(t, s, uuid.New())

	next, err := s.Refresh(ctx, p.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if next.LoginID != p.LoginID || next.AccountID != p.AccountID {
		t.Fatalf("rotation changed the login: %+v vs %+v", next, p)
	}
	if next.AccessToken == p.AccessToken || next.RefreshToken == p.RefreshToken {
		t.Fatal("rotation reused a token")
	}
	authOK(t, s, next.AccessToken, next)

	// The new refresh token rotates again.
	third, err := s.Refresh(ctx, next.RefreshToken)
	if err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	authOK(t, s, third.AccessToken, third)
}

// Contract §3: presenting a retired refresh token again revokes every token
// of that login, including the pair rotated from it.
func TestRefreshReuseRevokesTheLogin(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	acct := uuid.New()
	p := mustIssue(t, s, acct)
	other := mustIssue(t, s, acct) // another device of the same account

	stolen, err := s.Refresh(ctx, p.RefreshToken) // the attacker rotates first
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Refresh(ctx, p.RefreshToken) // the real app presents the old token
	if !errors.Is(err, token.ErrReused) || !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("reuse: got %v, want ErrReused", err)
	}

	authRejected(t, s, stolen.AccessToken)
	authRejected(t, s, p.AccessToken)
	if _, err := s.Refresh(ctx, stolen.RefreshToken); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("rotated refresh token survived reuse: %v", err)
	}
	// Repeating the reuse keeps failing.
	if _, err := s.Refresh(ctx, p.RefreshToken); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("second reuse: %v", err)
	}
	// Other logins of the account are untouched.
	authOK(t, s, other.AccessToken, other)
}

func TestRefreshRejectsUnknownAndMalformed(t *testing.T) {
	s, _ := newStore(t)
	p := mustIssue(t, s, uuid.New())
	for _, bad := range []string{"", "srt_short", "srt_" + strings.Repeat("B", 43), p.AccessToken} {
		if _, err := s.Refresh(context.Background(), bad); !errors.Is(err, token.ErrInvalid) || errors.Is(err, token.ErrReused) {
			t.Fatalf("refresh(%q): got %v, want ErrInvalid", bad, err)
		}
	}
	authOK(t, s, p.AccessToken, p) // a bad refresh attempt does not hurt the login
}

func TestRefreshTokenExpiresAfter30Days(t *testing.T) {
	s, mr := newStore(t)
	p := mustIssue(t, s, uuid.New())
	mr.FastForward(30*24*time.Hour + time.Second)
	if _, err := s.Refresh(context.Background(), p.RefreshToken); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("expired refresh token: got %v", err)
	}
}

// Each refresh restarts the 30-day lifetime (like the web session's sliding
// expiry).
func TestRefreshSlidesTheLoginLifetime(t *testing.T) {
	s, mr := newStore(t)
	p := mustIssue(t, s, uuid.New())
	mr.FastForward(20 * 24 * time.Hour)
	next, err := s.Refresh(context.Background(), p.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	mr.FastForward(20 * 24 * time.Hour) // 40 days after issue, 20 after refresh
	if _, err := s.Refresh(context.Background(), next.RefreshToken); err != nil {
		t.Fatalf("refresh 20 days after rotation: %v", err)
	}
}

func TestRevokeEndsOneLogin(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	acct := uuid.New()
	p := mustIssue(t, s, acct)
	other := mustIssue(t, s, acct)

	if err := s.Revoke(ctx, p.LoginID); err != nil {
		t.Fatal(err)
	}
	authRejected(t, s, p.AccessToken)
	if _, err := s.Refresh(ctx, p.RefreshToken); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("refresh after logout: %v", err)
	}
	authOK(t, s, other.AccessToken, other)

	if err := s.Revoke(ctx, p.LoginID); err != nil { // idempotent
		t.Fatalf("second revoke: %v", err)
	}
	if err := s.Revoke(ctx, "tl_unknown"); err != nil {
		t.Fatalf("unknown login: %v", err)
	}
}

func TestDeleteForAccount(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	acct, stranger := uuid.New(), uuid.New()
	a := mustIssue(t, s, acct)
	b := mustIssue(t, s, acct)
	c := mustIssue(t, s, acct)
	x := mustIssue(t, s, stranger)

	if err := s.DeleteOthersForAccount(ctx, acct, b.LoginID); err != nil { // password change from b
		t.Fatal(err)
	}
	authRejected(t, s, a.AccessToken)
	authRejected(t, s, c.AccessToken)
	authOK(t, s, b.AccessToken, b)
	authOK(t, s, x.AccessToken, x)

	if err := s.DeleteAllForAccount(ctx, acct); err != nil { // password reset
		t.Fatal(err)
	}
	authRejected(t, s, b.AccessToken)
	if _, err := s.Refresh(ctx, b.RefreshToken); !errors.Is(err, token.ErrInvalid) {
		t.Fatalf("refresh after reset: %v", err)
	}
	authOK(t, s, x.AccessToken, x)
	if err := s.DeleteAllForAccount(ctx, uuid.New()); err != nil {
		t.Fatalf("account without logins: %v", err)
	}
}

// Two requests racing with the same refresh token: exactly one gets a pair.
// The loser presents a token that is already used, which is reuse, so the
// winner's new pair is revoked too (the contract's strict rule; apps must not
// refresh in parallel).
func TestConcurrentRefreshOnlyOneWins(t *testing.T) {
	s, _ := newStore(t)
	p := mustIssue(t, s, uuid.New())

	const n = 8
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins []*token.Pair
	)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next, err := s.Refresh(context.Background(), p.RefreshToken)
			if err == nil {
				mu.Lock()
				wins = append(wins, next)
				mu.Unlock()
			} else if !errors.Is(err, token.ErrInvalid) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("%d refreshes succeeded, want exactly 1", len(wins))
	}
	authRejected(t, s, wins[0].AccessToken)
}
