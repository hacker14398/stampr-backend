//go:build integration

package passwordreset_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/async"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/auth/passwordreset"
	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/email"
	emailfake "github.com/hacker14398/stampr-backend/internal/email/fake"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

const oldPassword = "supersecret123"

var links = weblink.New("https://app.stampr.test/")

func testPool(t *testing.T) *pgxpool.Pool {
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
	return pool
}

func testSessions(t *testing.T) *session.Store {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return session.NewStore(rdb, session.Config{
		TTL:    time.Hour,
		Secret: "test-secret-at-least-32-characters-long",
		Cookie: session.DefaultCookieConfig(session.CookieName, "", false, time.Hour),
	})
}

func makeAccount(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo) *domain.Account {
	t.Helper()
	hash, err := password.Hash(oldPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	now := time.Now().UTC()
	a := &domain.Account{
		AccountType:     domain.AccountTypeIndividual,
		Email:           fmt.Sprintf("pwreset-%d@example.com", time.Now().UnixNano()),
		Phone:           fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash:    hash,
		Status:          domain.AccountStatusActive,
		PhoneVerifiedAt: &now,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

// tokenFromEmail extracts the token from the reset link in the body
// (contract §7: {WEB_BASE_URL}/reset/confirm?token=<token>).
func tokenFromEmail(t *testing.T, msg email.Message) string {
	t.Helper()
	const marker = "https://app.stampr.test/reset/confirm?token="
	i := strings.Index(msg.Text, marker)
	if i < 0 {
		t.Fatalf("token marker not found in email body: %q", msg.Text)
	}
	rest := msg.Text[i+len(marker):]
	return strings.SplitN(rest, "\n", 2)[0]
}

func TestResetRequestAndConfirm(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	tokens := postgres.NewPasswordResetTokenRepo(pool)
	sessions := testSessions(t)
	mailer := emailfake.New(slog.Default())
	svc := passwordreset.NewService(accounts, tokens, mailer, sessions, "no-reply@example.com", links)

	acc := makeAccount(t, ctx, accounts)
	sess, err := sessions.Create(ctx, httptest.NewRecorder(), acc.ID, "1.1.1.1", "ua")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	if err := svc.Request(ctx, acc.Email); err != nil {
		t.Fatalf("request: %v", err)
	}
	msg, ok := mailer.LastMessage(email.Address(acc.Email))
	if !ok {
		t.Fatal("no reset email sent")
	}
	token := tokenFromEmail(t, msg)

	if err := svc.Confirm(ctx, token, "newsecret123"); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	// Password updated.
	got, err := accounts.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	if !password.Verify(got.PasswordHash, "newsecret123") {
		t.Fatal("new password not set")
	}
	// All sessions revoked.
	if _, err := sessions.Get(ctx, sess.ID); err == nil {
		t.Fatal("session should be revoked after reset")
	}
	// Token is single-use: a second confirm fails.
	if err := svc.Confirm(ctx, token, "anothersecret1"); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("want validation_failed on reused token, got %v", err)
	}
}

func TestResetRequestUnknownEmailIsNoop(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	tokens := postgres.NewPasswordResetTokenRepo(pool)
	sessions := testSessions(t)
	mailer := emailfake.New(slog.Default())
	svc := passwordreset.NewService(accounts, tokens, mailer, sessions, "no-reply@example.com", links)

	addr := fmt.Sprintf("nobody-%d@example.com", time.Now().UnixNano())
	if err := svc.Request(ctx, addr); err != nil {
		t.Fatalf("request unknown email should be a no-op, got %v", err)
	}
	if _, ok := mailer.LastMessage(email.Address(addr)); ok {
		t.Fatal("no email should be sent for unknown address")
	}
}

func TestResetConfirmInvalidToken(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	tokens := postgres.NewPasswordResetTokenRepo(pool)
	sessions := testSessions(t)
	mailer := emailfake.New(slog.Default())
	svc := passwordreset.NewService(accounts, tokens, mailer, sessions, "no-reply@example.com", links)

	if err := svc.Confirm(ctx, "not-a-real-token", "newsecret123"); !apierr.Is(err, apierr.CodeValidationFailed) {
		t.Fatalf("want validation_failed, got %v", err)
	}
}

// blockingMailer holds every send until release is closed, standing in for a
// slow mail provider.
type blockingMailer struct {
	*emailfake.Provider
	release chan struct{}
}

func (m blockingMailer) Send(ctx context.Context, from, to email.Address, msg email.Message) error {
	<-m.release
	return m.Provider.Send(ctx, from, to, msg)
}

// M4: the request answers before the lookup and the mail, so a registered
// email does not take longer (or answer differently) than an unknown one.
func TestResetRequestRespondsBeforeMailing(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	acc := makeAccount(t, ctx, accounts)
	mailer := blockingMailer{Provider: emailfake.New(slog.Default()), release: make(chan struct{})}
	runner := async.NewRunner()
	svc := passwordreset.NewService(accounts, postgres.NewPasswordResetTokenRepo(pool), mailer, testSessions(t), "no-reply@example.com", links).
		WithDispatcher(runner)

	done := make(chan error, 1)
	go func() { done <- svc.Request(ctx, acc.Email) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Request waited for the mail provider")
	}

	close(mailer.release)
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := runner.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}
	if _, ok := mailer.LastMessage(email.Address(acc.Email)); !ok {
		t.Fatal("reset email was not sent in the background")
	}
}
