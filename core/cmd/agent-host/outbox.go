package main

import "sync"

// outbox writes values in push order on one goroutine that runs only
// while there is something to write.
type outbox struct {
	write   func(any)
	mu      sync.Mutex
	queue   []any
	running bool
	idle    *sync.Cond
}

func newOutbox(write func(any)) *outbox {
	o := &outbox{write: write}
	o.idle = sync.NewCond(&o.mu)
	return o
}

func (o *outbox) push(v any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.queue = append(o.queue, v)
	if !o.running {
		o.running = true
		go o.drain()
	}
}

func (o *outbox) drain() {
	for {
		o.mu.Lock()
		if len(o.queue) == 0 {
			o.running = false
			o.idle.Broadcast()
			o.mu.Unlock()
			return
		}
		batch := o.queue
		o.queue = nil
		o.mu.Unlock()
		for _, v := range batch {
			_ = guard("event write", func() { o.write(v) })
		}
	}
}

// flush waits until everything pushed so far is written.
func (o *outbox) flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for o.running {
		o.idle.Wait()
	}
}
