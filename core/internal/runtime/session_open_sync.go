package runtime

import (
	"context"
	"sync"
	"time"
)

// openSessionSyncs owns refreshes scheduled by opening a session. Its zero
// value is ready to use. The runtime context gates admission; once admitted,
// work retains its reader's cancellation and completion paths. Opening or
// deleting a chat does not cancel an admitted refresh.
type openSessionSyncs struct {
	mu      sync.Mutex
	pending map[string]chan struct{}
}

func (s *openSessionSyncs) start(ctx context.Context, sessionID string, refresh func()) {
	s.mu.Lock()
	if _, busy := s.pending[sessionID]; ctx.Err() != nil || busy {
		s.mu.Unlock()
		return
	}
	if s.pending == nil {
		s.pending = make(map[string]chan struct{})
	}
	done := make(chan struct{})
	s.pending[sessionID] = done
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.pending, sessionID)
			s.mu.Unlock()
			close(done)
		}()
		refresh()
	}()
}

// await lets deletion wait for the refresh active at lookup. Timing out does
// not cancel or forget that refresh. Codex reads have a runtime-derived timeout;
// Claude file reads must return themselves, so the wait is bounded separately.
func (s *openSessionSyncs) await(sessionID string, limit time.Duration) {
	s.mu.Lock()
	done := s.pending[sessionID]
	s.mu.Unlock()
	if done == nil {
		return
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
