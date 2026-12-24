package auth_test

import (
	"context"
	"encoding/json"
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
	"github.com/hacker14398/stampr-backend/internal/auth/token"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
)

// fakeTokens is a TokenService double.
type fakeTokens struct {
	issued     []uuid.UUID
	revoked    []string
	refreshErr error
	refreshed  []string
}

func (f *fakeTokens) Issue(_ context.Context, accountID uuid.UUID, _, _ string) (*token.Pair, error) {
	f.issued = append(f.issued, accountID)
	return &token.Pair{AccessToken: "sat_access", RefreshToken: "srt_refresh", LoginID: "tl_1", AccountID: accountID, ExpiresIn: 15 * time.Minute}, nil
}

func (f *fakeTokens) Refresh(_ context.Context, rt string) (*token.Pair, error) {
	f.refreshed = append(f.refreshed, rt)
	if f.refreshErr != nil {
		if errors.Is(f.refreshErr, token.ErrReused) {
			return &token.Pair{LoginID: "tl_1", AccountID: uuid.New()}, f.refreshErr
		}
		return nil, f.refreshErr
	}
	return &token.Pair{AccessToken: "sat_next", RefreshToken: "srt_next", LoginID: "tl_1", ExpiresIn: 15 * time.Minute}, nil
}

func (f *fakeTokens) Revoke(_ context.Context, loginID string) error {
	f.revoked = append(f.revoked, loginID)
	return nil
}

type fakeLogin struct{ account *domain.Account }

func (f fakeLogin) Login(context.Context, string, string, string) (*domain.Account, error) {
	return f.account, nil
}

func sessionStore(t *testing.T) *session.Store {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", false, time.Hour),
	})
}

func postWith(h http.HandlerFunc, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

func sessionCookieSet(rr *httptest.ResponseRecorder) bool {
	for _, c := range rr.Result().Cookies() {
		if c.Name == session.CookieName && c.MaxAge >= 0 && c.Value != "" {
			return true
		}
	}
	return false
}

func decodeMap(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return m
}

var tokenKeys = []string{"access_token", "refresh_token", "token_type", "expires_in"}

func assertTokenFields(t *testing.T, body map[string]any, access, refresh string) {
	t.Helper()
	if body["access_token"] != access || body["refresh_token"] != refresh || body["token_type"] != "Bearer" || body["expires_in"] != float64(900) {
		t.Fatalf("token fields: %v", body)
	}
}

func assertNoTokenFields(t *testing.T, body map[string]any) {
	t.Helper()
	for _, k := range tokenKeys {
		if _, ok := body[k]; ok {
			t.Fatalf("web response carries %s: %v", k, body)
		}
	}
}

const loginBody = `{"email":"a@example.com","password":"secret123"}`

func TestLoginModes(t *testing.T) {
	acct := &domain.Account{ID: uuid.New(), AccountType: domain.AccountTypeIndividual}

	t.Run("mobile gets tokens and no cookie", func(t *testing.T) {
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Login: fakeLogin{acct}, Sessions: sessionStore(t), Tokens: tokens})
		rr := postWith(h.Login, "/auth/login", loginBody, map[string]string{auth.ClientHeader: "mobile"})
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		if len(rr.Result().Cookies()) != 0 {
			t.Fatalf("cookies set in token mode: %v", rr.Result().Cookies())
		}
		body := decodeMap(t, rr)
		assertTokenFields(t, body, "sat_access", "srt_refresh")
		if body["account_id"] != acct.ID.String() || body["account_type"] != "individual" || body["must_change_password"] != false {
			t.Fatalf("web fields missing from mobile body: %v", body)
		}
		if len(tokens.issued) != 1 || tokens.issued[0] != acct.ID {
			t.Fatalf("issued %v", tokens.issued)
		}
	})

	t.Run("header value is case-insensitive", func(t *testing.T) {
		h := auth.NewHandler(auth.Deps{Login: fakeLogin{acct}, Sessions: sessionStore(t), Tokens: &fakeTokens{}})
		rr := postWith(h.Login, "/auth/login", loginBody, map[string]string{auth.ClientHeader: " Mobile "})
		assertTokenFields(t, decodeMap(t, rr), "sat_access", "srt_refresh")
	})

	for _, hdr := range []string{"", "web", "mobile-ish"} {
		t.Run("web mode with header "+hdr, func(t *testing.T) {
			tokens := &fakeTokens{}
			h := auth.NewHandler(auth.Deps{Login: fakeLogin{acct}, Sessions: sessionStore(t), Tokens: tokens})
			rr := postWith(h.Login, "/auth/login", loginBody, map[string]string{auth.ClientHeader: hdr})
			if rr.Code != http.StatusOK || !sessionCookieSet(rr) {
				t.Fatalf("status %d, cookie %v", rr.Code, rr.Result().Cookies())
			}
			assertNoTokenFields(t, decodeMap(t, rr))
			if len(tokens.issued) != 0 {
				t.Fatal("tokens issued in web mode")
			}
		})
	}
}

const verifyBody = `{"phone":"+919876543210","code":"123456","purpose":"signup"}`

func TestVerifyOTPModes(t *testing.T) {
	acct := &domain.Account{ID: uuid.New()}

	t.Run("web: cookie, body is only verified", func(t *testing.T) {
		h := auth.NewHandler(auth.Deps{Signup: &fakeSignup{verified: acct}, Sessions: sessionStore(t), Tokens: &fakeTokens{}})
		rr := postWith(h.VerifyOTP, "/auth/verify-otp", verifyBody, nil)
		if rr.Code != http.StatusOK || !sessionCookieSet(rr) {
			t.Fatalf("status %d cookies %v", rr.Code, rr.Result().Cookies())
		}
		body := decodeMap(t, rr)
		if len(body) != 1 || body["verified"] != true {
			t.Fatalf("body %v (session_id must be gone)", body)
		}
	})

	t.Run("mobile: tokens, no session cookie", func(t *testing.T) {
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Signup: &fakeSignup{verified: acct}, Sessions: sessionStore(t), Tokens: tokens})
		rr := postWith(h.VerifyOTP, "/auth/verify-otp", verifyBody, map[string]string{auth.ClientHeader: "mobile"})
		if rr.Code != http.StatusOK || sessionCookieSet(rr) {
			t.Fatalf("status %d cookies %v", rr.Code, rr.Result().Cookies())
		}
		body := decodeMap(t, rr)
		if body["verified"] != true || len(body) != 5 {
			t.Fatalf("body %v", body)
		}
		assertTokenFields(t, body, "sat_access", "srt_refresh")
		if len(tokens.issued) != 1 || tokens.issued[0] != acct.ID {
			t.Fatalf("issued %v", tokens.issued)
		}
	})
}

func TestRefreshToken(t *testing.T) {
	t.Run("rotates", func(t *testing.T) {
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Tokens: tokens})
		rr := post(h.RefreshToken, "/auth/token/refresh", `{"refresh_token":"srt_old"}`)
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		body := decodeMap(t, rr)
		if len(body) != 4 {
			t.Fatalf("body %v", body)
		}
		assertTokenFields(t, body, "sat_next", "srt_next")
		if len(tokens.refreshed) != 1 || tokens.refreshed[0] != "srt_old" {
			t.Fatalf("refreshed %v", tokens.refreshed)
		}
	})

	for name, err := range map[string]error{"invalid": token.ErrInvalid, "reused": token.ErrReused} {
		t.Run(name+" is 401 invalid_refresh_token", func(t *testing.T) {
			h := auth.NewHandler(auth.Deps{Tokens: &fakeTokens{refreshErr: err}})
			rr := post(h.RefreshToken, "/auth/token/refresh", `{"refresh_token":"srt_old"}`)
			if rr.Code != http.StatusUnauthorized || decodeError(t, rr).Error.Code != string(apierr.CodeInvalidRefreshToken) {
				t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
			}
		})
	}

	t.Run("redis failure is 500, not 401", func(t *testing.T) {
		h := auth.NewHandler(auth.Deps{Tokens: &fakeTokens{refreshErr: errors.New("redis: i/o timeout")}})
		rr := post(h.RefreshToken, "/auth/token/refresh", `{"refresh_token":"srt_old"}`)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status %d", rr.Code)
		}
	})

	t.Run("missing token is 400", func(t *testing.T) {
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Tokens: tokens})
		rr := post(h.RefreshToken, "/auth/token/refresh", `{}`)
		if rr.Code != http.StatusBadRequest || len(tokens.refreshed) != 0 {
			t.Fatalf("status %d", rr.Code)
		}
	})
}

func TestLogoutModes(t *testing.T) {
	t.Run("bearer revokes the token login", func(t *testing.T) {
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Sessions: sessionStore(t), Tokens: tokens})
		req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
		req = req.WithContext(session.WithSession(req.Context(), &session.Session{ID: "tl_9", AccountID: uuid.New(), Mode: session.ModeBearer}))
		rr := httptest.NewRecorder()
		h.Logout(rr, req)
		if rr.Code != http.StatusNoContent || len(tokens.revoked) != 1 || tokens.revoked[0] != "tl_9" {
			t.Fatalf("status %d revoked %v", rr.Code, tokens.revoked)
		}
		if len(rr.Result().Cookies()) != 0 {
			t.Fatal("bearer logout touched cookies")
		}
	})

	t.Run("cookie deletes the session", func(t *testing.T) {
		store := sessionStore(t)
		tokens := &fakeTokens{}
		h := auth.NewHandler(auth.Deps{Sessions: store, Tokens: tokens})
		sess, err := store.Create(context.Background(), httptest.NewRecorder(), uuid.New(), "", "")
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
		req = req.WithContext(session.WithSession(req.Context(), sess))
		rr := httptest.NewRecorder()
		h.Logout(rr, req)
		if rr.Code != http.StatusNoContent || len(tokens.revoked) != 0 {
			t.Fatalf("status %d revoked %v", rr.Code, tokens.revoked)
		}
		if _, err := store.Get(context.Background(), sess.ID); !errors.Is(err, session.ErrNotFound) {
			t.Fatalf("session survived logout: %v", err)
		}
	})
}

// Contract §1: full_name is passed to the service and cookies_non_essential
// is an accepted consent type.
func TestSignupPassesFullNameAndCookieConsent(t *testing.T) {
	svc := &fakeSignup{}
	h := auth.NewHandler(auth.Deps{Signup: svc})
	body := `{"account_type":"individual","email":"a@example.com","phone":"+919876543210","password":"secret123",
		"full_name":"Asha Verma",
		"consents":[{"type":"processing","version":"v1.0","granted":true},{"type":"cookies_non_essential","version":"v1.0","granted":true}]}`
	rr := post(h.Signup, "/auth/signup", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	if svc.lastInput.FullName == nil || *svc.lastInput.FullName != "Asha Verma" {
		t.Fatalf("full name %v", svc.lastInput.FullName)
	}
	if len(svc.lastInput.Consents) != 2 || svc.lastInput.Consents[1].Type != domain.ConsentTypeCookiesNonEssential {
		t.Fatalf("consents %+v", svc.lastInput.Consents)
	}
}
