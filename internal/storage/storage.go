// Package storage defines the object-storage contract (ADR-005 / spec §7.2).
//
// Callers depend only on Provider. Concrete backends (S3, …) live in subpackages
// and are selected at startup in internal/wiring — never imported from handlers
// or domain services. The fake provider keeps objects in memory so the whole
// upload → scan → store → download pipeline runs with no AWS.
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// Provider is object storage across named buckets. Implementations must honour
// ctx cancellation on network calls.
type Provider interface {
	// Put writes size bytes from r under bucket/key with the given content type.
	Put(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) error
	// Get opens the object for reading; the caller must Close it.
	Get(ctx context.Context, bucket, key string) (io.ReadCloser, error)
	// Copy duplicates an object between buckets (used for raw → clean/quarantine).
	Copy(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error
	// Delete removes an object; deleting a missing object is not an error.
	Delete(ctx context.Context, bucket, key string) error
	// PresignGetURL returns a time-limited download URL for bucket/key.
	PresignGetURL(ctx context.Context, bucket, key string, ttl time.Duration) (string, error)
}

// Sentinel errors callers can branch on.
var (
	ErrNotFound  = errors.New("storage object not found")
	ErrPermanent = errors.New("permanent storage failure")
	ErrTransient = errors.New("transient storage failure")
)
