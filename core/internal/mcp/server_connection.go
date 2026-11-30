package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

var closedChan = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// ensure starts the server if it should be running and returns a
// channel closed once the current attempt settles; nil if it can't run.
func (s *server) ensure() <-chan struct{} {
	s.mu.Lock()
	if s.removed || !s.runnable() {
		s.mu.Unlock()
		return nil
	}
	switch s.state {
	case StateReady:
		s.mu.Unlock()
		return closedChan
	case StateStarting:
		ch := s.ready
		s.mu.Unlock()
		return ch
	case StateFailed:
		// Startup failures wait for a config change or manual restart;
		// a crash after a good start is retried within the budget.
		if !s.crashed {
			s.mu.Unlock()
			return closedChan
		}
		now := time.Now()
		s.crashes = slices.DeleteFunc(s.crashes, func(t time.Time) bool { return now.Sub(t) > crashWindow })
		if len(s.crashes) >= crashBudget {
			s.err = fmt.Sprintf("crashed %d times in %v; restart it from Settings → MCP", len(s.crashes), crashWindow)
			s.crashed = false
			s.mu.Unlock()
			s.m.publish(s.status())
			return closedChan
		}
		s.restarts++
	}
	ch := s.startLocked()
	s.mu.Unlock()
	if ch != nil {
		s.m.publish(s.status())
	}
	return ch
}

func (s *server) startLocked() chan struct{} {
	if !s.m.beginServerWork() {
		return nil
	}
	s.gen++
	s.state, s.err, s.crashed = StateStarting, "", false
	s.ready = make(chan struct{})
	go s.connect(s.gen, s.ready)
	return s.ready
}

func (s *server) connect(gen int, ready chan struct{}) {
	defer close(ready)
	cfg := expand(s.cfg, s.key.folder)
	ctx, cancel := context.WithTimeout(s.m.ctx, cfg.StartupTimeout())
	defer cancel()
	if s.connectClient(ctx, cfg, gen) {
		s.m.publish(s.status())
	}
}

// connectClient completes resource ownership before status delivery: a callback
// must be able to wait for Close without joining the callback's own goroutine.
func (s *server) connectClient(ctx context.Context, cfg ServerConfig, gen int) bool {
	defer s.m.serverWork.Done()
	// The client already dispatches tools-changed callbacks asynchronously.
	c, err := Connect(ctx, s.key.name, cfg, Options{OnToolsChanged: func() { s.relist(gen) }})
	var list []Tool
	if err == nil {
		if list, err = c.ListTools(ctx); err != nil {
			_ = c.Close()
			err = fmt.Errorf("tools/list: %w", err)
		}
	}
	if err != nil && ctx.Err() == context.DeadlineExceeded && s.m.ctx.Err() == nil {
		err = fmt.Errorf("did not start within %v: %w", cfg.StartupTimeout(), err)
	}
	s.mu.Lock()
	if gen != s.gen || s.removed {
		s.mu.Unlock()
		if c != nil {
			_ = c.Close()
		}
		return false
	}
	if err != nil {
		s.state, s.err = StateFailed, err.Error()
		s.mu.Unlock()
		return true
	}
	if s.last != nil {
		if old := s.last.Stderr(); old != "" {
			if !strings.HasSuffix(old, "\n") {
				old += "\n"
			}
			s.prevStderr = tailString(s.prevStderr+old+"--- restarted ---\n", maxStatusStderr)
		}
	}
	s.client, s.last, s.tools = c, c, list
	s.info, s.instructions = c.ServerInfo(), c.Instructions()
	s.state = StateReady
	s.mu.Unlock()
	go s.watch(gen, c)
	return true
}

// watch marks the server failed when its connection dies on its own.
func (s *server) watch(gen int, c *Client) {
	<-c.Done()
	s.mu.Lock()
	if gen != s.gen || s.client != c {
		s.mu.Unlock()
		return
	}
	s.client = nil
	s.state, s.crashed = StateFailed, true
	if err := c.Err(); err != nil {
		s.err = err.Error()
	}
	s.crashes = append(s.crashes, time.Now())
	s.mu.Unlock()
	s.m.publish(s.status())
}

// acquire returns a live client, (re)starting the server if allowed.
func (s *server) acquire(ctx context.Context) (*Client, error) {
	ch := s.ensure()
	if ch == nil {
		return nil, fmt.Errorf("MCP server %q is no longer configured", s.key.name)
	}
	select {
	case <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil, fmt.Errorf("MCP server %q is unavailable: %s", s.key.name, s.err)
	}
	return s.client, nil
}

// reset stops the connection and clears failure state.
func (s *server) reset() {
	s.mu.Lock()
	s.gen++
	c := s.client
	s.client = nil
	s.state, s.err, s.crashed, s.crashes = StateStopped, "", false, nil
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// remove stops the server for good.
func (s *server) remove() {
	s.mu.Lock()
	s.removed = true
	s.gen++
	c := s.client
	s.client = nil
	s.state = StateStopped
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}
