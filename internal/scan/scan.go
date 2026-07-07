// Package scan defines the antivirus-scanning contract (ADR-005 / spec §7.2).
//
// Callers depend only on Scanner. Concrete engines (ClamAV, …) live in
// subpackages and are selected at startup in internal/wiring. The fake scanner
// flags the EICAR test token so the infected path is exercisable in tests
// without a real engine.
package scan

import (
	"context"
	"errors"
	"io"
)

// Result is the outcome of a scan. Signature names the matched threat when
// Clean is false (for logging/audit).
type Result struct {
	Clean     bool
	Signature string
}

// Scanner scans a byte stream for malware. Implementations must honour ctx
// cancellation.
type Scanner interface {
	Scan(ctx context.Context, r io.Reader) (Result, error)
}

// ErrScanFailed is returned when the engine could not complete a scan (distinct
// from a clean/infected verdict).
var ErrScanFailed = errors.New("virus scan failed")
