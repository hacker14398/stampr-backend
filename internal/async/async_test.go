package async_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/async"
)

func TestRunnerDetachesFromRequestContextAndWaits(t *testing.T) {
	r := async.NewRunner()
	reqCtx, cancel := context.WithCancel(context.Background())

	var ran atomic.Bool
	r.Go(reqCtx, "test", func(ctx context.Context) error {
		time.Sleep(20 * time.Millisecond)
		if ctx.Err() != nil {
			t.Error("task context was cancelled with the request")
		}
		ran.Store(true)
		return errors.New("logged, not returned")
	})
	cancel() // the response has been written; the task must keep going

	waitCtx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if err := r.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}
	if !ran.Load() {
		t.Fatal("task did not run")
	}
}

func TestInlineRecoversPanics(t *testing.T) {
	async.Inline{}.Go(context.Background(), "boom", func(context.Context) error { panic("boom") })
}
