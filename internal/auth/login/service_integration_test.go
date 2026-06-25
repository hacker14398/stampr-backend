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

	"github.com/itachi47/stampr-backend/internal/auth/login"
	"github.com/itachi47/stampr-backend/internal/auth/password"
	"github.com/itachi47/stampr-backend/internal/domain"
	"github.com/itachi47/stampr-backend/internal/http/apierr"
	"github.com/itachi47/stampr-backend/internal/ratelimit"
	"github.com/itachi47/stampr-backend/internal/repo/postgres"
)

// testLimiter returns a real failure limiter backed by an in-process miniredis,
// so credential tests exercise the same code path as production without Docker.
func testLimiter(t *testing.T) *ratelimit.FailureLimiter {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return ratelimit.NewFailureLimiter(rdb, "ratelimit:login:fail:", login.MaxFailures, login.Window)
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
		now := time.Now().UTC()
		a.PhoneVerifiedAt = &now
		if err := accounts.Update(ctx, a); err != nil {
			t.Fatalf("update account: %v", err)
		}
	}
	return a
}

func TestLoginSuccess(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := login.NewService(accounts, testLimiter(t))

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
	svc := login.NewService(accounts, testLimiter(t))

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
	svc := login.NewService(accounts, testLimiter(t))

	_, err := svc.Login(ctx, fmt.Sprintf("nobody-%d@example.com", time.Now().UnixNano()), testPassword, "1.2.3.4")
	if !apierr.Is(err, apierr.CodeUnauthenticated) {
		t.Fatalf("want unauthenticated, got %v", err)
	}
}

func TestLoginUnverifiedPhone(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	accounts := postgres.NewAccountRepo(pool)
	svc := login.NewService(accounts, testLimiter(t))

	acc := makeAccount(t, ctx, accounts, false)

	_, err := svc.Login(ctx, acc.Email, testPassword, "1.2.3.4")
	if !apierr.Is(err, apierr.CodeForbidden) {
		t.Fatalf("want forbidden, got %v", err)
	}
}
