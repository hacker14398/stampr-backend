// Package token implements the mobile apps' bearer tokens (Phase 1 contract
// §2-4): an opaque access token valid for 15 minutes and an opaque refresh
// token valid for 30 days that can be used once.
//
// A "login" is one sign-in on one device. It owns the access and refresh
// tokens issued to that device and every pair rotated from them, so revoking
// the login (logout, refresh-token reuse, password change or reset) kills all
// of them at once.
//
// Everything lives in Redis, next to the web sessions. Only SHA-256 hashes of
// tokens are stored, as key names; a copy of Redis cannot be replayed as a
// token. Keys:
//
//	token:user:login:<login id>         hash   account, created_at, ip, ua (TTL: refresh TTL, renewed on refresh)
//	token:user:access:<sha256(token)>   hash   login, account               (TTL: access TTL)
//	token:user:refresh:<sha256(token)>  hash   login, account, state        (TTL: refresh TTL)
//	token:user:account:<account id>     set    login ids                    (TTL: longest login)
//
// A token is honoured only while its login key exists. A refresh token's
// state goes from "active" to "used" when it is exchanged; the used record is
// kept until it would have expired, so presenting it again is recognised as
// reuse and revokes the login.
package token

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
)

// Lifetimes from the Phase 1 contract.
const (
	DefaultAccessTTL  = 15 * time.Minute
	DefaultRefreshTTL = 30 * 24 * time.Hour
)

// Type is the token_type returned with every pair.
const Type = "Bearer"

// Token prefixes make the two kinds easy to tell apart in logs and secret
// scanners; the rest is 32 random bytes, base64url. Clients treat tokens as
// opaque strings.
const (
	accessPrefix  = "sat_"
	refreshPrefix = "srt_"
	loginPrefix   = "tl_"
)

const (
	keyLogin   = "token:user:login:"
	keyAccess  = "token:user:access:"
	keyRefresh = "token:user:refresh:"
	keyAccount = "token:user:account:"
)

const (
	stateActive = "active"
	stateUsed   = "used"
)

var (
	// ErrInvalid is returned by Refresh for a refresh token that is unknown,
	// expired, already used, or whose login was revoked.
	ErrInvalid = errors.New("token: invalid, expired or revoked")
	// ErrReused is returned by Refresh when a refresh token that was already
	// exchanged is presented again. The login and all its tokens have been
	// revoked. It wraps ErrInvalid.
	ErrReused = fmt.Errorf("%w: refresh token reused, login revoked", ErrInvalid)
)

// Pair is a freshly issued access + refresh token pair.
type Pair struct {
	AccessToken  string
	RefreshToken string
	// LoginID identifies the login the pair belongs to (not secret; never a
	// token). It is the Session.ID of requests made with the access token.
	LoginID   string
	AccountID uuid.UUID
	// ExpiresIn is the access token's lifetime.
	ExpiresIn time.Duration
}

// Config sets the token lifetimes. Zero values mean the contract defaults;
// tests shorten them.
type Config struct {
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

// Store issues, checks, rotates and revokes bearer tokens in Redis.
type Store struct {
	rdb        redis.Cmdable
	accessTTL  time.Duration
	refreshTTL time.Duration
	now        func() time.Time
}

// NewStore returns a Redis-backed token store.
func NewStore(rdb redis.Cmdable, cfg Config) *Store {
	if cfg.AccessTTL <= 0 {
		cfg.AccessTTL = DefaultAccessTTL
	}
	if cfg.RefreshTTL <= 0 {
		cfg.RefreshTTL = DefaultRefreshTTL
	}
	return &Store{rdb: rdb, accessTTL: cfg.AccessTTL, refreshTTL: cfg.RefreshTTL, now: time.Now}
}

// compile-time checks.
var (
	_ session.BearerAuthenticator = (*Store)(nil)
	_ session.AccountRevoker      = (*Store)(nil)
)

// AccessTTL is the access token lifetime (the expires_in of every pair).
func (s *Store) AccessTTL() time.Duration { return s.accessTTL }

// Issue starts a new login for accountID and returns its first token pair.
func (s *Store) Issue(ctx context.Context, accountID uuid.UUID, ip, userAgent string) (*Pair, error) {
	loginID, err := randomToken(loginPrefix, 16)
	if err != nil {
		return nil, err
	}
	access, refresh, err := newPair()
	if err != nil {
		return nil, err
	}
	acct := accountID.String()
	now := s.now().UTC()

	_, err = s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, keyLogin+loginID,
			"account", acct,
			"created_at", now.Format(time.RFC3339Nano),
			"ip", ip,
			"ua", truncate(userAgent, 512))
		p.PExpire(ctx, keyLogin+loginID, s.refreshTTL)
		p.HSet(ctx, keyAccess+hash(access), "login", loginID, "account", acct)
		p.PExpire(ctx, keyAccess+hash(access), s.accessTTL)
		p.HSet(ctx, keyRefresh+hash(refresh), "login", loginID, "account", acct, "state", stateActive)
		p.PExpire(ctx, keyRefresh+hash(refresh), s.refreshTTL)
		p.SAdd(ctx, keyAccount+acct, loginID)
		p.PExpire(ctx, keyAccount+acct, s.refreshTTL)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("issue tokens: %w", err)
	}
	return &Pair{AccessToken: access, RefreshToken: refresh, LoginID: loginID, AccountID: accountID, ExpiresIn: s.accessTTL}, nil
}

// Authenticate resolves an access token to its login. It returns
// session.ErrNotFound when the token is malformed, unknown, expired or its
// login was revoked, and other errors only for Redis failures.
func (s *Store) Authenticate(ctx context.Context, accessToken string) (*session.Session, error) {
	if !wellFormed(accessToken, accessPrefix) {
		return nil, session.ErrNotFound
	}
	rec, err := s.rdb.HMGet(ctx, keyAccess+hash(accessToken), "login", "account").Result()
	if err != nil {
		return nil, fmt.Errorf("load access token: %w", err)
	}
	loginID, acct := str(rec, 0), str(rec, 1)
	if loginID == "" || acct == "" {
		return nil, session.ErrNotFound
	}
	login, err := s.rdb.HMGet(ctx, keyLogin+loginID, "account", "created_at", "ip", "ua").Result()
	if err != nil {
		return nil, fmt.Errorf("load token login: %w", err)
	}
	if str(login, 0) != acct { // revoked (key gone), or a record that does not match
		return nil, session.ErrNotFound
	}
	accountID, err := uuid.Parse(acct)
	if err != nil {
		return nil, session.ErrNotFound
	}
	created, _ := time.Parse(time.RFC3339Nano, str(login, 1))
	return &session.Session{
		ID:         loginID,
		AccountID:  accountID,
		CreatedAt:  created,
		LastSeenAt: s.now().UTC(),
		IPAddress:  str(login, 2),
		UserAgent:  str(login, 3),
		Mode:       session.ModeBearer,
	}, nil
}

// rotateScript exchanges a refresh token atomically, so two requests with the
// same token can never both succeed.
//
// KEYS: 1 old refresh, 2 login, 3 account set, 4 new access, 5 new refresh.
// ARGV: 1 login id, 2 account id, 3 access TTL ms, 4 refresh TTL ms.
// Returns 1 rotated, 0 invalid (unknown, expired, login revoked), -1 reuse
// (the token was already used: the login is revoked).
var rotateScript = redis.NewScript(`
local state = redis.call('HGET', KEYS[1], 'state')
if not state or redis.call('HGET', KEYS[1], 'login') ~= ARGV[1] then
  return 0
end
if state ~= 'active' then
  redis.call('DEL', KEYS[2])
  redis.call('SREM', KEYS[3], ARGV[1])
  return -1
end
if redis.call('HGET', KEYS[2], 'account') ~= ARGV[2] then
  return 0
end
redis.call('HSET', KEYS[1], 'state', 'used')
redis.call('HSET', KEYS[4], 'login', ARGV[1], 'account', ARGV[2])
redis.call('PEXPIRE', KEYS[4], ARGV[3])
redis.call('HSET', KEYS[5], 'login', ARGV[1], 'account', ARGV[2], 'state', 'active')
redis.call('PEXPIRE', KEYS[5], ARGV[4])
redis.call('PEXPIRE', KEYS[2], ARGV[4])
redis.call('SADD', KEYS[3], ARGV[1])
if redis.call('PTTL', KEYS[3]) < tonumber(ARGV[4]) then
  redis.call('PEXPIRE', KEYS[3], ARGV[4])
end
return 1
`)

// Refresh exchanges a refresh token for a new pair and retires the old token.
// The login's lifetime restarts (30 days from now), like the web session's
// sliding expiry. It returns ErrInvalid for an unknown, expired or revoked
// token and ErrReused (which wraps ErrInvalid) when a retired token is
// presented again; in that case every token of the login has been revoked.
func (s *Store) Refresh(ctx context.Context, refreshToken string) (*Pair, error) {
	if !wellFormed(refreshToken, refreshPrefix) {
		return nil, ErrInvalid
	}
	oldKey := keyRefresh + hash(refreshToken)
	rec, err := s.rdb.HMGet(ctx, oldKey, "login", "account").Result()
	if err != nil {
		return nil, fmt.Errorf("load refresh token: %w", err)
	}
	loginID, acct := str(rec, 0), str(rec, 1)
	if loginID == "" || acct == "" {
		return nil, ErrInvalid
	}
	accountID, err := uuid.Parse(acct)
	if err != nil {
		return nil, ErrInvalid
	}

	access, refresh, err := newPair()
	if err != nil {
		return nil, err
	}
	keys := []string{oldKey, keyLogin + loginID, keyAccount + acct, keyAccess + hash(access), keyRefresh + hash(refresh)}
	res, err := rotateScript.Run(ctx, s.rdb, keys,
		loginID, acct, s.accessTTL.Milliseconds(), s.refreshTTL.Milliseconds()).Int()
	if err != nil {
		return nil, fmt.Errorf("rotate refresh token: %w", err)
	}
	switch res {
	case 1:
		return &Pair{AccessToken: access, RefreshToken: refresh, LoginID: loginID, AccountID: accountID, ExpiresIn: s.accessTTL}, nil
	case -1:
		return &Pair{LoginID: loginID, AccountID: accountID}, ErrReused
	default:
		return nil, ErrInvalid
	}
}

// Revoke ends one login (logout): its access and refresh tokens stop working
// at once. Revoking an unknown or already revoked login is not an error.
func (s *Store) Revoke(ctx context.Context, loginID string) error {
	acct, err := s.rdb.HGet(ctx, keyLogin+loginID, "account").Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("revoke login: %w", err)
	}
	_, err = s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, keyLogin+loginID)
		p.SRem(ctx, keyAccount+acct, loginID)
		return nil
	})
	if err != nil {
		return fmt.Errorf("revoke login: %w", err)
	}
	return nil
}

// DeleteAllForAccount revokes every token login of the account (password
// reset).
func (s *Store) DeleteAllForAccount(ctx context.Context, accountID uuid.UUID) error {
	return s.DeleteOthersForAccount(ctx, accountID, "")
}

// DeleteOthersForAccount revokes every token login of the account except
// keepID (password change from a mobile device keeps that device signed in).
func (s *Store) DeleteOthersForAccount(ctx context.Context, accountID uuid.UUID, keepID string) error {
	setKey := keyAccount + accountID.String()
	ids, err := s.rdb.SMembers(ctx, setKey).Result()
	if err != nil {
		return fmt.Errorf("list token logins: %w", err)
	}
	var drop []any
	for _, id := range ids {
		if id != keepID {
			drop = append(drop, id)
		}
	}
	if len(drop) == 0 {
		return nil
	}
	_, err = s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		for _, id := range drop {
			p.Del(ctx, keyLogin+id.(string))
		}
		p.SRem(ctx, setKey, drop...)
		return nil
	})
	if err != nil {
		return fmt.Errorf("revoke token logins: %w", err)
	}
	return nil
}

func newPair() (access, refresh string, err error) {
	if access, err = randomToken(accessPrefix, 32); err != nil {
		return "", "", err
	}
	if refresh, err = randomToken(refreshPrefix, 32); err != nil {
		return "", "", err
	}
	return access, refresh, nil
}

func randomToken(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// hash is the storage form of a token: hex SHA-256. Tokens are 256 random
// bits, so an unsalted hash cannot be reversed or guessed.
func hash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// wellFormed rejects obviously wrong input before it reaches Redis.
func wellFormed(tok, prefix string) bool {
	return strings.HasPrefix(tok, prefix) && len(tok) == len(prefix)+43
}

// str returns the i-th HMGET value as a string ("" for a missing field).
func str(vals []any, i int) string {
	if i >= len(vals) {
		return ""
	}
	v, _ := vals[i].(string)
	return v
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
