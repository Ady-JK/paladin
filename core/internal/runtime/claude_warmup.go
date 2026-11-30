package runtime

import (
	"context"
	"sync"
)

// claudeWarmups owns the catalog preloads scheduled by session opens. Its zero
// value is ready; admission and shutdown share a lock so Wait cannot miss work.
type claudeWarmups struct {
	mu      sync.Mutex
	closed  bool
	pending sync.WaitGroup
}

// start runs run in the background and reports whether it was admitted. Work is
// refused once ctx is cancelled or close has begun.
func (w *claudeWarmups) start(ctx context.Context, run func()) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || ctx.Err() != nil {
		return false
	}
	w.pending.Add(1)
	go func() {
		defer w.pending.Done()
		run()
	}()
	return true
}

// The runtime cancels metadata loaders before joining their warm-up callers.
func (w *claudeWarmups) close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.pending.Wait()
}
