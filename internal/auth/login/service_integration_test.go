//go:build integration

package login_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/login"
	"github.com/hacker14398/stampr-backend/internal/auth/password"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/apierr"
	"github.com/hacker14398/stampr-backend/internal/ratelimit"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/repo/postgres"
)

// newLogin returns a login service with real failure limiters backed by an
// in-process miniredis, so credential tests exercise the same code path as
// production without Docker.
func newLogin(t *testing.T, accounts repo.AccountRepo) *login.Service {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return login.NewService(accounts,
		ratelimit.NewFailureLimiter(rdb, "ratelimit:login:fail:", login.MaxFailures, login.Window),
		ratelimit.NewFailureLimiter(rdb, "ratelimit:login:email:", login.MaxFailures, login.Window),
	)
}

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

const testPassword = "secret12"

// makeAccount inserts an active account with the shared test password.
func makeAccount(t *testing.T, ctx context.Context, accounts *postgres.AccountRepo, phoneVerified bool) *domain.Account {
	t.Helper()
	hash, err := password.Hash(testPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	a := &domain.Account{
		AccountType:  domain.AccountTypeIndividual,
		Email:        fmt.Sprintf("login-%d@example.com", time.Now().UnixNano()),
		Phone:        fmt.Sprintf("+9199%08d", time.Now().UnixNano()%1_0000_0000),
		PasswordHash: hash,
		Status:       domain.AccountStatusActive,
	}
	if err := accounts.Create(ctx, a); err != nil {
		t.Fatalf("create account: %v", err)
	}
	if phoneVerified {
		verified, err := accounts.MarkPhoneVerified(ctx, a.ID, time.Now().UTC())
		if err != nil {
			t.Fatalf("verify phone: %v", err)
		}
		a = verified
	}
	return a
}

func TestLoginSuccess(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newLogin(t, accounts)

	acc := makeAccount(t, ctx, accounts, true)

	got, err := svc.Login(ctx, acc.Email, testPassword, "1.2.3.4")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if got.ID != acc.ID {
		t.Fatalf("account id: got %s want %s", got.ID, acc.ID)
	}
}

func TestLoginWrongPassword(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newLogin(t, accounts)

	acc := makeAccount(t, ctx, accounts, true)

	_, err := svc.Login(ctx, acc.Email, "wrongpassword1", "1.2.3.4")
	if !apierr.Is(err, apierr.CodeUnauthenticated) {
		t.Fatalf("want unauthenticated, got %v", err)
	}
}

func TestLoginUnknownEmail(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newLogin(t, accounts)

	_, err := svc.Login(ctx, fmt.Sprintf("nobody-%d@example.com", time.Now().UnixNano()), testPassword, "1.2.3.4")
	if !apierr.Is(err, apierr.CodeUnauthenticated) {
		t.Fatalf("want unauthenticated, got %v", err)
	}
}

func TestLoginUnverifiedPhone(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := newLogin(t, accounts)

	acc := makeAccount(t, ctx, accounts, false)

	_, err := svc.Login(ctx, acc.Email, testPassword, "1.2.3.4")
	if !apierr.Is(err, apierr.CodeForbidden) {
		t.Fatalf("want forbidden, got %v", err)
	}
}

// racingAccounts wraps the real repo and runs onRead right after login's
// GetByEmail returns, i.e. inside the ~250 ms bcrypt window.
type racingAccounts struct {
	*postgres.AccountRepo
	onRead func()
}

func (r racingAccounts) GetByEmail(ctx context.Context, email string) (*domain.Account, error) {
	a, err := r.AccountRepo.GetByEmail(ctx, email)
	if err == nil && r.onRead != nil {
		r.onRead()
	}
	return a, err
}

// H3: a password reset or change that lands between login's read and its
// write must survive. Login used to write the whole row back, restoring the
// old password_hash.
func TestLoginDoesNotUndoConcurrentPasswordChange(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	acc := makeAccount(t, ctx, accounts, true)

	newHash, err := password.Hash("brandnew123")
	if err != nil {
		t.Fatal(err)
	}
	racing := racingAccounts{AccountRepo: accounts, onRead: func() {
		if err := accounts.UpdatePassword(ctx, acc.ID, newHash); err != nil {
			t.Errorf("concurrent password change: %v", err)
		}
	}}
	svc := newLogin(t, racing)

	// Login with the old password succeeds (it was valid when read)...
	if _, err := svc.Login(ctx, acc.Email, testPassword, "1.2.3.4"); err != nil {
		t.Fatalf("login: %v", err)
	}

	// ...but the new password is what is stored afterwards.
	stored, err := accounts.GetByID(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.PasswordHash != newHash {
		t.Fatal("login wrote back the stale password hash (H3)")
	}
	if !password.Verify(stored.PasswordHash, "brandnew123") {
		t.Fatal("new password does not verify")
	}
	if stored.LastLoginAt == nil {
		t.Fatal("last_login_at not stamped")
	}
}
