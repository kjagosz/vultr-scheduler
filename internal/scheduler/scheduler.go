package scheduler

import (
	"context"
	"time"
)

// TickFunc is a function that performs one scheduler pass.
// It should be idempotent and short-running per item; blocking is acceptable within reason.
// The provided context will be cancelled when Stop is called or parent context is done.
type TickFunc func(ctx context.Context)

type Scheduler struct {
	Tick TickFunc
}

func New(tick TickFunc) *Scheduler { return &Scheduler{Tick: tick} }

// Start runs the scheduler loop until ctx is done.
func (s *Scheduler) Start(ctx context.Context) {
	if s == nil || s.Tick == nil {
		return
	}
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	// run once immediately
	s.Tick(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Derive a child context per tick to allow cancellation propagation
			child, cancel := context.WithCancel(ctx)
			s.Tick(child)
			cancel()
		}
	}
}
