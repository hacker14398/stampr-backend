//go:build integration

// End-to-end auth flows through the real router and middleware (CSRF,
// session.Load, RequireAuth) against Postgres and Redis.
//
// Redis is the real server when TEST_REDIS_URL is set (CI and the Phase 1
// check run use it; pick a DB index nothing else uses, e.g.
// redis://localhost:6379/12), otherwise an in-process miniredis. Keys are
// random per test, so a shared DB is safe and nothing is flushed.
package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/login"
	"github.com/hacker14398/stampr-backend/internal/auth/otp"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordchange"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordreset"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/auth/signup"
	"github.com/hacker14398/stampr-backend/internal/auth/token"
	"github.com/hacker14398/stampr-backend/internal/config"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/email"
	emailfake "github.com/hacker14398/stampr-backend/internal/email/fake"
	authhandler "github.com/hacker14398/stampr-backend/internal/http/handlers/auth"
	mehandler "github.com/hacker14398/stampr-backend/internal/http/handlers/me"
	"github.com/hacker14398/stampr-backend/internal/notify/template"
	"github.com/hacker14398/stampr-backend/internal/profile"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/server"
	"github.com/hacker14398/stampr-backend/internal/sms"
	smsfake "github.com/hacker14398/stampr-backend/internal/sms/fake"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

const (
	webOrigin    = "https://stampr.in"
	flowPassword = "supersecret123"
)

type flow struct {
	t        *testing.T
	h        http.Handler
	accounts *postgres.AccountRepo
	sms      *smsfake.Provider
	mail     *emailfake.Provider
	tokens   *token.Store
	sessions *session.Store
	mr       *miniredis.Miniredis // nil when running against real Redis
}

func testRedis(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	if url := os.Getenv("TEST_REDIS_URL"); url != "" {
		opts, err := redis.ParseURL(url)
		if err != nil {
			t.Fatalf("TEST_REDIS_URL: %v", err)
		}
		rdb := redis.NewClient(opts)
		if err := rdb.Ping(context.Background()).Err(); err != nil {
			t.Fatalf("redis ping: %v", err)
		}
		t.Cleanup(func() { _ = rdb.Close() })
		return rdb, nil
	}
	mr := miniredis.RunT(t)
	return redis.NewClient(&redis.Options{Addr: mr.Addr()}), mr
}

func newFlow(t *testing.T, tokenCfg token.Config) *flow {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	rdb, mr := testRedis(t)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tokens := token.NewStore(rdb, tokenCfg)
	sessions := session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", true, time.Hour),
	}).WithBearer(tokens)

	accounts := postgres.NewAccountRepo(pool)
	smsProvider := smsfake.New(log, template.NewRegistry(nil))
	mailer := emailfake.New(log)
	otpSvc := otp.NewService(postgres.NewOTPRepo(pool), smsProvider)
	links := weblink.New("https://stampr.in")
	logins := session.Revokers{sessions, tokens}
	prefix := fmt.Sprintf("test:%d:", rand.Int64())

	auth := authhandler.NewHandler(authhandler.Deps{
		Signup: signup.NewService(accounts, accounts, otpSvc),
		Login: login.NewService(accounts,
			ratelimit.NewFailureLimiter(rdb, prefix+"login:ip:", login.MaxFailures, login.Window),
			ratelimit.NewFailureLimiter(rdb, prefix+"login:email:", login.MaxFailures, login.Window)),
		PasswordReset:  passwordreset.NewService(accounts, postgres.NewPasswordResetTokenRepo(pool), mailer, logins, "no-reply@stampr.in", links),
		PasswordChange: passwordchange.NewService(accounts, otpSvc, logins),
		Sessions:       sessions,
		Tokens:         tokens,
	})
	me := mehandler.NewHandler(accounts, profile.NewService(accounts, postgres.NewEmailVerificationTokenRepo(pool), mailer, "no-reply@stampr.in", links))
	cfg := &config.Config{
		Env:                config.EnvProduction, // CSRF as in production
		SessionCookieName:  session.CookieName,
		CORSAllowedOrigins: []string{webOrigin},
		MaxUploadBytes:     10 << 20,
	}
	h := server.New(cfg, log, pool, rdb, sessions, auth, me, nil, nil, nil, nil, nil, nil).Handler()
	return &flow{t: t, h: h, accounts: accounts, sms: smsProvider, mail: mailer, tokens: tokens, sessions: sessions, mr: mr}
}

// advance moves Redis time forward: FastForward on miniredis, a real sleep
// against a real server (keep d short there).
func (f *flow) advance(d time.Duration) {
	if f.mr != nil {
		f.mr.FastForward(d)
		return
	}
	time.Sleep(d)
}

type req struct {
	method, path, body string
	bearer             string
	cookies            []*http.Cookie
	headers            map[string]string
}

func (f *flow) do(r req) *httptest.ResponseRecorder {
	f.t.Helper()
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	hr := httptest.NewRequest(r.method, r.path, body)
	hr.RemoteAddr = "198.51.100.10:5000"
	if r.body != "" {
		hr.Header.Set("Content-Type", "application/json")
	}
	if r.bearer != "" {
		hr.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	for _, c := range r.cookies {
		hr.AddCookie(c)
	}
	for k, v := range r.headers {
		hr.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	f.h.ServeHTTP(rr, hr)
	return rr
}

func jsonBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return m
}

func expect(t *testing.T, rr *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
	if code != "" {
		if got := errorCode(t, rr); got != code {
			t.Fatalf("code %q, want %q", got, code)
		}
	}
}

func uniqueContact() (string, string) {
	n := rand.Int64N(1_0000_0000)
	return fmt.Sprintf("flow-%d-%d@example.com", time.Now().UnixNano(), n), fmt.Sprintf("+9198%08d", n)
}

// verifiedAccount creates a phone-verified individual account directly.
func (f *flow) verifiedAccount(fullName string) *domain.Account {
	f.t.Helper()
	hash, err := password.Hash(flowPassword)
	if err != nil {
		f.t.Fatal(err)
	}
	mail, phone := uniqueContact()
	a := &domain.Account{AccountType: domain.AccountTypeIndividual, Email: mail, Phone: phone, PasswordHash: hash, FullName: &fullName}
	if err := f.accounts.Create(context.Background(), a); err != nil {
		f.t.Fatalf("create: %v", err)
	}
	v, err := f.accounts.MarkPhoneVerified(context.Background(), a.ID, time.Now().UTC())
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

type pair struct{ access, refresh string }

func (f *flow) mobileLogin(a *domain.Account) pair {
	f.t.Helper()
	rr := f.do(req{method: "POST", path: "/api/v1/auth/login",
		body:    fmt.Sprintf(`{"email":%q,"password":%q}`, a.Email, flowPassword),
		headers: map[string]string{"X-Stampr-Client": "mobile"}})
	expect(f.t, rr, http.StatusOK, "")
	if len(rr.Result().Cookies()) != 0 {
		f.t.Fatalf("mobile login set cookies: %v", rr.Result().Cookies())
	}
	b := jsonBody(f.t, rr)
	if b["token_type"] != "Bearer" || b["expires_in"] != f.tokens.AccessTTL().Seconds() || b["account_id"] != a.ID.String() {
		f.t.Fatalf("mobile login body %v", b)
	}
	return pair{access: b["access_token"].(string), refresh: b["refresh_token"].(string)}
}

func (f *flow) webLogin(a *domain.Account) []*http.Cookie {
	f.t.Helper()
	rr := f.do(req{method: "POST", path: "/api/v1/auth/login",
		body:    fmt.Sprintf(`{"email":%q,"password":%q}`, a.Email, flowPassword),
		headers: map[string]string{"Origin": webOrigin}})
	expect(f.t, rr, http.StatusOK, "")
	assertNoTokens(f.t, jsonBody(f.t, rr))
	return rr.Result().Cookies()
}

func assertNoTokens(t *testing.T, b map[string]any) {
	t.Helper()
	for _, k := range []string{"access_token", "refresh_token", "token_type", "expires_in", "session_id"} {
		if _, ok := b[k]; ok {
			t.Fatalf("web body carries %s: %v", k, b)
		}
	}
}

func (f *flow) refresh(rt string) *httptest.ResponseRecorder {
	return f.do(req{method: "POST", path: "/api/v1/auth/token/refresh", body: fmt.Sprintf(`{"refresh_token":%q}`, rt)})
}

func (f *flow) meWithBearer(access string) *httptest.ResponseRecorder {
	return f.do(req{method: "GET", path: "/api/v1/me", bearer: access})
}

// Contract §2-4: mobile login -> Bearer /me -> refresh rotates -> reusing the
// old refresh token is rejected and kills the new pair -> logout revokes.
func TestMobileTokenLifecycle(t *testing.T) {
	f := newFlow(t, token.Config{})
	a := f.verifiedAccount("Meera Nair")
	p := f.mobileLogin(a)

	rr := f.meWithBearer(p.access)
	expect(t, rr, http.StatusOK, "")
	if b := jsonBody(t, rr); b["display_name"] != "Meera" || b["full_name"] != "Meera Nair" || b["account_id"] != a.ID.String() {
		t.Fatalf("/me %v", b)
	}

	rr = f.refresh(p.refresh)
	expect(t, rr, http.StatusOK, "")
	b := jsonBody(t, rr)
	if len(b) != 4 || b["token_type"] != "Bearer" || b["expires_in"] != float64(900) {
		t.Fatalf("refresh body %v", b)
	}
	next := pair{access: b["access_token"].(string), refresh: b["refresh_token"].(string)}
	if next.access == p.access || next.refresh == p.refresh {
		t.Fatal("refresh did not rotate")
	}
	expect(t, f.meWithBearer(next.access), http.StatusOK, "")

	// Reuse of the retired refresh token: 401, and the rotated pair dies too.
	expect(t, f.refresh(p.refresh), http.StatusUnauthorized, "invalid_refresh_token")
	expect(t, f.meWithBearer(next.access), http.StatusUnauthorized, "unauthenticated")
	expect(t, f.refresh(next.refresh), http.StatusUnauthorized, "invalid_refresh_token")

	// A new login works; logout with Bearer revokes it.
	q := f.mobileLogin(a)
	expect(t, f.meWithBearer(q.access), http.StatusOK, "")
	expect(t, f.do(req{method: "POST", path: "/api/v1/auth/logout", bearer: q.access}), http.StatusNoContent, "")
	expect(t, f.meWithBearer(q.access), http.StatusUnauthorized, "unauthenticated")
	expect(t, f.refresh(q.refresh), http.StatusUnauthorized, "invalid_refresh_token")

	// Garbage and unknown tokens.
	expect(t, f.refresh("srt_nope"), http.StatusUnauthorized, "invalid_refresh_token")
	expect(t, f.meWithBearer("sat_nope"), http.StatusUnauthorized, "unauthenticated")
}

// Expiry against the real Redis TTLs (short lifetimes so the test can wait).
func TestTokenExpiry(t *testing.T) {
	f := newFlow(t, token.Config{AccessTTL: time.Second, RefreshTTL: 3 * time.Second})
	a := f.verifiedAccount("Arjun Rao")
	p := f.mobileLogin(a)
	expect(t, f.meWithBearer(p.access), http.StatusOK, "")

	f.advance(1500 * time.Millisecond)
	expect(t, f.meWithBearer(p.access), http.StatusUnauthorized, "unauthenticated")
	rr := f.refresh(p.refresh) // refresh token still valid
	expect(t, rr, http.StatusOK, "")
	next := jsonBody(t, rr)
	expect(t, f.meWithBearer(next["access_token"].(string)), http.StatusOK, "")

	f.advance(3500 * time.Millisecond)
	expect(t, f.refresh(next["refresh_token"].(string)), http.StatusUnauthorized, "invalid_refresh_token")
}

// The CSRF bearer exemption: cookies on a Bearer request are dropped, so the
// request acts only as the token's account, even from a foreign Origin; the
// same request without the token is refused.
func TestBearerRequestIgnoresCookies(t *testing.T) {
	f := newFlow(t, token.Config{})
	mobileUser := f.verifiedAccount("Mobile User")
	webUser := f.verifiedAccount("Web User")
	p := f.mobileLogin(mobileUser)
	webCookies := f.webLogin(webUser)

	rr := f.do(req{method: "PATCH", path: "/api/v1/me", body: `{"full_name":"Renamed By Bearer"}`,
		bearer: p.access, cookies: webCookies, headers: map[string]string{"Origin": "https://evil.example"}})
	expect(t, rr, http.StatusOK, "")
	if b := jsonBody(t, rr); b["account_id"] != mobileUser.ID.String() || b["display_name"] != "Renamed" {
		t.Fatalf("bearer PATCH acted as %v", b)
	}
	if got, _ := f.accounts.GetByID(context.Background(), webUser.ID); *got.FullName != "Web User" {
		t.Fatal("cookie account was modified")
	}

	// Same write with only the cookie, from the foreign origin: CSRF 403.
	rr = f.do(req{method: "PATCH", path: "/api/v1/me", body: `{"full_name":"Evil"}`,
		cookies: webCookies, headers: map[string]string{"Origin": "https://evil.example"}})
	expect(t, rr, http.StatusForbidden, "origin_not_allowed")

	// A bad bearer token with a good cookie is 401, never the cookie's account.
	rr = f.do(req{method: "GET", path: "/api/v1/me", bearer: "sat_bad", cookies: webCookies})
	expect(t, rr, http.StatusUnauthorized, "unauthenticated")
}

// A password change from a mobile device keeps that device signed in and
// revokes every other login: other devices' tokens and web sessions.
func TestPasswordChangeRevokesOtherLogins(t *testing.T) {
	f := newFlow(t, token.Config{})
	a := f.verifiedAccount("Divya Menon")
	phoneA := f.mobileLogin(a)
	phoneB := f.mobileLogin(a)
	web := f.webLogin(a)
	expect(t, f.do(req{method: "GET", path: "/api/v1/me", cookies: web}), http.StatusOK, "")

	expect(t, f.do(req{method: "POST", path: "/api/v1/auth/password/change", body: `{"action":"initiate"}`, bearer: phoneA.access}), http.StatusOK, "")
	code, ok := f.sms.LastOTP(sms.E164Phone(a.Phone))
	if !ok {
		t.Fatal("no OTP sent")
	}
	rr := f.do(req{method: "POST", path: "/api/v1/auth/password/change", bearer: phoneA.access,
		body: fmt.Sprintf(`{"action":"confirm","current_password":%q,"new_password":"newsecret456","otp_code":%q}`, flowPassword, code)})
	expect(t, rr, http.StatusOK, "")

	expect(t, f.meWithBearer(phoneA.access), http.StatusOK, "")
	expect(t, f.refresh(phoneA.refresh), http.StatusOK, "")
	expect(t, f.meWithBearer(phoneB.access), http.StatusUnauthorized, "unauthenticated")
	expect(t, f.refresh(phoneB.refresh), http.StatusUnauthorized, "invalid_refresh_token")
	expect(t, f.do(req{method: "GET", path: "/api/v1/me", cookies: web}), http.StatusUnauthorized, "unauthenticated")
}

// A password reset revokes everything: web sessions and every token login.
func TestPasswordResetRevokesTokenLogins(t *testing.T) {
	f := newFlow(t, token.Config{})
	a := f.verifiedAccount("Farah Khan")
	phone := f.mobileLogin(a)
	web := f.webLogin(a)

	expect(t, f.do(req{method: "POST", path: "/api/v1/auth/password/reset/request", body: fmt.Sprintf(`{"email":%q}`, a.Email)}), http.StatusOK, "")
	msg, ok := f.mail.LastMessage(email.Address(a.Email))
	if !ok {
		t.Fatal("no reset email")
	}
	const link = "https://stampr.in/reset/confirm?token="
	i := strings.Index(msg.Text, link)
	if i < 0 || !strings.Contains(msg.Text, "Hi Farah,") {
		t.Fatalf("reset email body %q", msg.Text)
	}
	tok := strings.SplitN(msg.Text[i+len(link):], "\n", 2)[0]
	expect(t, f.do(req{method: "POST", path: "/api/v1/auth/password/reset/confirm",
		body: fmt.Sprintf(`{"token":%q,"new_password":"newsecret456"}`, tok)}), http.StatusOK, "")

	expect(t, f.meWithBearer(phone.access), http.StatusUnauthorized, "unauthenticated")
	expect(t, f.refresh(phone.refresh), http.StatusUnauthorized, "invalid_refresh_token")
	expect(t, f.do(req{method: "GET", path: "/api/v1/me", cookies: web}), http.StatusUnauthorized, "unauthenticated")
}

// Web signup with full_name -> verify (cookie, no session_id) -> /me shows
// display_name; the same signup verified from a mobile client gets tokens.
func TestSignupWithFullNameWebAndMobile(t *testing.T) {
	f := newFlow(t, token.Config{})
	for _, mobile := range []bool{false, true} {
		t.Run(fmt.Sprintf("mobile=%v", mobile), func(t *testing.T) {
			mail, phone := uniqueContact()
			hdr := map[string]string{"Origin": webOrigin}
			if mobile {
				hdr = map[string]string{"X-Stampr-Client": "mobile"}
			}
			rr := f.do(req{method: "POST", path: "/api/v1/auth/signup", headers: hdr, body: fmt.Sprintf(`{
				"account_type":"individual","email":%q,"phone":%q,"password":%q,"full_name":"  Rohan Gupta ",
				"consents":[{"type":"processing","version":"v1.0","granted":true},
				            {"type":"embassy_sharing","version":"v1.0","granted":true},
				            {"type":"cookies_non_essential","version":"v1.0","granted":true}]}`, mail, phone, flowPassword)})
			expect(t, rr, http.StatusCreated, "")
			binding := rr.Result().Cookies()
			code, ok := f.sms.LastOTP(sms.E164Phone(phone))
			if !ok {
				t.Fatal("no OTP")
			}

			rr = f.do(req{method: "POST", path: "/api/v1/auth/verify-otp", headers: hdr, cookies: binding,
				body: fmt.Sprintf(`{"phone":%q,"code":%q,"purpose":"signup"}`, phone, code)})
			expect(t, rr, http.StatusOK, "")
			b := jsonBody(t, rr)
			if _, ok := b["session_id"]; ok || b["verified"] != true {
				t.Fatalf("verify body %v", b)
			}

			var me *httptest.ResponseRecorder
			if mobile {
				for _, c := range rr.Result().Cookies() {
					if c.Name == session.CookieName && c.MaxAge >= 0 {
						t.Fatal("mobile verify set the session cookie")
					}
				}
				me = f.meWithBearer(b["access_token"].(string))
			} else {
				assertNoTokens(t, b)
				me = f.do(req{method: "GET", path: "/api/v1/me", cookies: rr.Result().Cookies()})
			}
			expect(t, me, http.StatusOK, "")
			mb := jsonBody(t, me)
			if mb["full_name"] != "Rohan Gupta" || mb["display_name"] != "Rohan" {
				t.Fatalf("/me %v", mb)
			}
			// Contract addendum: GET /me always carries the email-change state.
			if pe, ok := mb["pending_email"]; mb["email_change_pending"] != false || !ok || pe != nil {
				t.Fatalf("/me email-change state %v", mb)
			}
		})
	}
}
