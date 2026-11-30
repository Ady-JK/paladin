package claude

import "sync"

// Subscription is a lossless queue. The reader never blocks on an approval UI,
// so control replies and cancellation continue even during a pending question.
type Subscription struct {
	mu    sync.Mutex
	queue []Raw
	wake  chan struct{}
}

func newSubscription() *Subscription { return &Subscription{wake: make(chan struct{}, 1)} }
func (s *Subscription) push(r Raw) {
	s.mu.Lock()
	s.queue = append(s.queue, r)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Subscription) Wake() <-chan struct{} { return s.wake }
func (s *Subscription) Peek() (Raw, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil, false
	}
	return s.queue[0], true
}
func (s *Subscription) Next() (Raw, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil, false
	}
	r := s.queue[0]
	s.queue[0] = nil
	s.queue = s.queue[1:]
	return r, true
}
