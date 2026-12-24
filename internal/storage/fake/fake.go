// Package fake implements storage.Provider in memory for local development and
// tests. Safe for dev; never use in production.
package fake

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"sync"
	"time"

	"github.com/hacker14398/stampr-backend/internal/storage"
)

type object struct {
	data        []byte
	contentType string
}

// Provider is an in-memory object store keyed by bucket then key.
type Provider struct {
	mu      sync.Mutex
	buckets map[string]map[string]object
}

var _ storage.Provider = (*Provider)(nil)

// New returns an empty in-memory storage provider.
func New() *Provider {
	return &Provider{buckets: make(map[string]map[string]object)}
}

func (p *Provider) Put(ctx context.Context, bucket, key string, r io.Reader, _ int64, contentType string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrTransient, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.buckets[bucket] == nil {
		p.buckets[bucket] = make(map[string]object)
	}
	p.buckets[bucket][key] = object{data: data, contentType: contentType}
	return nil
}

func (p *Provider) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	obj, ok := p.buckets[bucket][key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(obj.data)), nil
}

func (p *Provider) Copy(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	obj, ok := p.buckets[srcBucket][srcKey]
	if !ok {
		return storage.ErrNotFound
	}
	if p.buckets[dstBucket] == nil {
		p.buckets[dstBucket] = make(map[string]object)
	}
	p.buckets[dstBucket][dstKey] = obj
	return nil
}

func (p *Provider) Delete(ctx context.Context, bucket, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.buckets[bucket], key)
	return nil
}

func (p *Provider) PresignGetURL(_ context.Context, bucket, key string, ttl time.Duration) (string, error) {
	return fmt.Sprintf("https://fake-storage.local/%s/%s?ttl=%d", bucket, url.PathEscape(key), int64(ttl.Seconds())), nil
}

// --- test helpers ---

// Has reports whether an object exists at bucket/key.
func (p *Provider) Has(bucket, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.buckets[bucket][key]
	return ok
}

// Bytes returns the stored bytes at bucket/key (nil if absent).
func (p *Provider) Bytes(bucket, key string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buckets[bucket][key].data
}
