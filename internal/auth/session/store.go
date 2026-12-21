package session

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	keyPrefix        = "session:user:"
	accountSetPrefix = "session:user:account:"
)

// Store persists user sessions in Redis.
type Store struct {
	rdb    redis.Cmdable
	ttl    time.Duration
	cookie CookieConfig
	secret string
	bearer BearerAuthenticator // nil: Authorization: Bearer is not accepted
}

// BearerAuthenticator resolves a bearer access token to the login it belongs
// to. It returns ErrNotFound for an unknown, expired or revoked token and any
// other error for an infrastructure failure. *token.Store satisfies it.
type BearerAuthenticator interface {
	Authenticate(ctx context.Context, accessToken string) (*Session, error)
}

// WithBearer makes Load and RequireAuth accept Authorization: Bearer access
// tokens, resolved by b, wherever the session cookie is accepted. It returns
// s for chaining.
func (s *Store) WithBearer(b BearerAuthenticator) *Store {
	s.bearer = b
	return s
}

// Config configures the session store.
type Config struct {
	TTL    time.Duration
	Cookie CookieConfig
	Secret string
}

// NewStore returns a Redis-backed session store.
func NewStore(rdb redis.Cmdable, cfg Config) *Store {
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultTTL
	}
	return &Store{
		rdb:    rdb,
		ttl:    cfg.TTL,
		cookie: cfg.Cookie,
		secret: cfg.Secret,
	}
}

// CookieConfig returns the cookie settings for this store.
func (s *Store) CookieConfig() CookieConfig { return s.cookie }

// Create starts a new session for accountID and writes the cookie.
func (s *Store) Create(ctx context.Context, w http.ResponseWriter, accountID uuid.UUID, ip, userAgent string) (*Session, error) {
	id, err := newSessionID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	sess := &Session{
		ID:         id,
		AccountID:  accountID,
		CreatedAt:  now,
		LastSeenAt: now,
		IPAddress:  ip,
		UserAgent:  userAgent,
		Mode:       ModeCookie,
	}
	if err := s.save(ctx, sess); err != nil {
		return nil, err
	}
	SetCookie(w, id, s.cookie, s.secret)
	return sess, nil
}

// Get loads a session by id.
func (s *Store) Get(ctx context.Context, id string) (*Session, error) {
	return s.load(ctx, id)
}

// refreshScript re-saves a session only if its key still exists (SET … XX),
// and only then re-adds it to the account index, all atomically. A session
// deleted by logout, password change or reset between the request's Get and
// this refresh therefore stays deleted (M3).
var refreshScript = redis.NewScript(`
local ok = redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2], 'XX')
if not ok then
  return 0
end
redis.call('SADD', KEYS[2], ARGV[3])
redis.call('PEXPIRE', KEYS[2], ARGV[2])
return 1
`)

// Refresh updates last_seen_at and extends the TTL (sliding expiry). It never
// recreates a session: if the session was revoked after it was loaded,
// Refresh returns ErrNotFound and the caller must treat the request as
// unauthenticated.
func (s *Store) Refresh(ctx context.Context, sess *Session) error {
	sess.LastSeenAt = time.Now().UTC()
	raw, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	n, err := refreshScript.Run(ctx, s.rdb,
		[]string{keyPrefix + sess.ID, accountKey(sess.AccountID)},
		raw, s.ttl.Milliseconds(), sess.ID).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete removes one session and clears the cookie when w is non-nil.
func (s *Store) Delete(ctx context.Context, id string, w http.ResponseWriter) error {
	sess, err := s.load(ctx, id)
	if err != nil {
		if w != nil {
			ClearCookie(w, s.cookie)
		}
		return err
	}
	pipe := s.rdb.Pipeline()
	pipe.Del(ctx, keyPrefix+id)
	pipe.SRem(ctx, accountKey(sess.AccountID), id)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	if w != nil {
		ClearCookie(w, s.cookie)
	}
	return nil
}

// DeleteAllForAccount removes every session for an account.
func (s *Store) DeleteAllForAccount(ctx context.Context, accountID uuid.UUID) error {
	ids, err := s.rdb.SMembers(ctx, accountKey(accountID)).Result()
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	pipe := s.rdb.Pipeline()
	for _, id := range ids {
		pipe.Del(ctx, keyPrefix+id)
	}
	pipe.Del(ctx, accountKey(accountID))
	_, err = pipe.Exec(ctx)
	return err
}

// DeleteOthersForAccount removes every session for an account except keepID.
// Used after a password change to revoke other devices while keeping the
// caller's current session alive.
func (s *Store) DeleteOthersForAccount(ctx context.Context, accountID uuid.UUID, keepID string) error {
	ids, err := s.rdb.SMembers(ctx, accountKey(accountID)).Result()
	if err != nil {
		return err
	}
	pipe := s.rdb.Pipeline()
	removed := make([]any, 0, len(ids))
	for _, id := range ids {
		if id == keepID {
			continue
		}
		pipe.Del(ctx, keyPrefix+id)
		removed = append(removed, id)
	}
	if len(removed) == 0 {
		return nil
	}
	pipe.SRem(ctx, accountKey(accountID), removed...)
	_, err = pipe.Exec(ctx)
	return err
}

func (s *Store) save(ctx context.Context, sess *Session) error {
	raw, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, keyPrefix+sess.ID, raw, s.ttl)
	pipe.SAdd(ctx, accountKey(sess.AccountID), sess.ID)
	pipe.Expire(ctx, accountKey(sess.AccountID), s.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) load(ctx context.Context, id string) (*Session, error) {
	raw, err := s.rdb.Get(ctx, keyPrefix+id).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, fmt.Errorf("decode session: %w", err)
	}
	sess.Mode = ModeCookie
	return &sess, nil
}

func newSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func accountKey(accountID uuid.UUID) string {
	return accountSetPrefix + accountID.String()
}
