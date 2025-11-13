package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerStartCallsTick(t *testing.T) {
	var calls int32
	tick := func(ctx context.Context) {
		atomic.AddInt32(&calls, 1)
	}
	s := New(tick)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Run scheduler in background, stop shortly after first tick
	go s.Start(ctx)
	// Wait a bit for the immediate call
	time.Sleep(50 * time.Millisecond)
	if atomic.LoadInt32(&calls) == 0 {
		t.Fatalf("expected at least one tick call")
	}
}
