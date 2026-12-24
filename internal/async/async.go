// Package async runs small fire-and-forget tasks after a response has been
// written, so an unauthenticated endpoint answers in the same time whether or
// not its target exists (M4: password-reset mail, OTP resend).
//
// This is an interim, in-process mechanism: a task that is running when the
// process dies is lost. It moves to the worker and transactional outbox
// (TECHNICAL-DESIGN D5, review T1) when those land.
package async

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hacker14398/stampr-backend/internal/observability"
)

// Dispatcher runs fn, now or later. Errors are logged, never returned.
type Dispatcher interface {
	Go(ctx context.Context, name string, fn func(context.Context) error)
}

// DefaultTimeout bounds each background task.
const DefaultTimeout = 30 * time.Second

// Runner runs each task in its own goroutine on a context detached from the
// request's cancellation (values such as the request-scoped logger are kept).
type Runner struct {
	wg      sync.WaitGroup
	timeout time.Duration
}

// NewRunner returns a goroutine-backed dispatcher.
func NewRunner() *Runner { return &Runner{timeout: DefaultTimeout} }

// Go starts fn in the background.
func (r *Runner) Go(ctx context.Context, name string, fn func(context.Context) error) {
	r.wg.Add(1)
	detached := context.WithoutCancel(ctx)
	go func() {
		defer r.wg.Done()
		ctx, cancel := context.WithTimeout(detached, r.timeout)
		defer cancel()
		run(ctx, name, fn)
	}()
}

// Wait blocks until every started task has finished or ctx is done. Call it on
// shutdown after the HTTP server has stopped accepting requests.
func (r *Runner) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("background tasks still running: %w", ctx.Err())
	}
}

// Inline runs tasks synchronously on the caller's goroutine. It is the default
// for services built without a dispatcher, and what tests use.
type Inline struct{}

// Go runs fn immediately.
func (Inline) Go(ctx context.Context, name string, fn func(context.Context) error) {
	run(ctx, name, fn)
}

func run(ctx context.Context, name string, fn func(context.Context) error) {
	log := observability.LoggerFrom(ctx)
	defer func() {
		if rec := recover(); rec != nil {
			log.Error("background task panicked", "task", name, "panic", fmt.Sprint(rec))
		}
	}()
	if err := fn(ctx); err != nil {
		log.Error("background task failed", "task", name, "err", err)
	}
}
