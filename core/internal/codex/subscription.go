package codex

import "sync"

// Subscription is an unbounded queue of one thread's messages, so a slow
// consumer never blocks the process's stdout reader.
type Subscription struct {
	mu    sync.Mutex
	queue []Inbound
	// Never closed: shutdown can race with a final push. The closed flag ends
	// consumption after queued messages have been drained.
	wake    chan struct{}
	closed  bool
	release func()
}

func newSubscription(release func()) *Subscription {
	return &Subscription{wake: make(chan struct{}, 1), release: release}
}

func (s *Subscription) push(m Inbound) {
	s.mu.Lock()
	if !s.closed {
		s.queue = append(s.queue, m)
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Subscription) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Close stops delivery and frees the thread for another subscriber.
func (s *Subscription) Close() {
	s.close()
	if s.release != nil {
		s.release()
	}
}

// Peek returns the oldest message without removing it.
func (s *Subscription) Peek() (m Inbound, ok, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) > 0 {
		return s.queue[0], true, false
	}
	return Inbound{}, false, s.closed
}

// Pop drops the oldest message.
func (s *Subscription) Pop() {
	s.mu.Lock()
	if len(s.queue) > 0 {
		s.queue = s.queue[1:]
	}
	s.mu.Unlock()
}

// Done reports that the subscription ended and everything queued was read.
func (s *Subscription) Done() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed && len(s.queue) == 0
}

// Wake is signalled whenever Next may have something to return.
func (s *Subscription) Wake() <-chan struct{} { return s.wake }

// Next pops the oldest message; ok is false when none is queued. Closed
// reports that the subscription ended (the process died or Close ran) and
// is drained.
func (s *Subscription) Next() (m Inbound, ok, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) > 0 {
		m = s.queue[0]
		s.queue = s.queue[1:]
		return m, true, false
	}
	return Inbound{}, false, s.closed
}
