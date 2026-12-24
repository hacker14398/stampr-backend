// Package fake implements scan.Scanner for local development and tests. It
// flags the standard EICAR antivirus test token as infected and treats
// everything else as clean. Safe for dev; never use in production.
package fake

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/hacker14398/stampr-backend/internal/scan"
)

// eicarToken is the canonical EICAR test-file marker. A file containing it is
// reported infected so tests can deterministically drive the quarantine path.
var eicarToken = []byte(`EICAR-STANDARD-ANTIVIRUS-TEST-FILE`)

// Scanner is a deterministic in-memory virus scanner.
type Scanner struct{}

var _ scan.Scanner = (*Scanner)(nil)

// New returns a fake scanner.
func New() *Scanner { return &Scanner{} }

// Scan reads the stream and reports infected only if it contains the EICAR token.
func (s *Scanner) Scan(ctx context.Context, r io.Reader) (scan.Result, error) {
	if err := ctx.Err(); err != nil {
		return scan.Result{}, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return scan.Result{}, fmt.Errorf("%w: %w", scan.ErrScanFailed, err)
	}
	if bytes.Contains(data, eicarToken) {
		return scan.Result{Clean: false, Signature: "EICAR-TEST"}, nil
	}
	return scan.Result{Clean: true}, nil
}
