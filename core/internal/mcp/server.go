package mcp

import (
	"context"
	"slices"
	"sync"
	"time"
	"unicode/utf8"
)

// server is one configured server and its current connection. gen
// counts connection attempts so a stale attempt or watcher can tell it
// was superseded.
type server struct {
	m       *Manager
	key     serverKey
	cfg     ServerConfig
	sig     string
	trusted bool

	mu      sync.Mutex
	removed bool
	state   string
	err     string
	crashed bool
	gen     int
	ready   chan struct{}
	client  *Client
	last    *Client
	// prevStderr is the tail of earlier processes' stderr, kept across
	// restarts so a crash still explains itself.
	prevStderr   string
	tools        []Tool
	info         Implementation
	instructions string
	restarts     int
	crashes      []time.Time
}

func newServer(m *Manager, k serverKey, cfg ServerConfig, sig string, trusted bool) *server {
	s := &server{m: m, key: k, cfg: cfg, sig: sig, trusted: trusted, state: StateStopped}
	switch {
	case !cfg.IsEnabled():
		s.state = StateDisabled
	case !trusted:
		s.state = StateUntrusted
	}
	return s
}

// runnable: enabled and, for folder servers, trusted.
func (s *server) runnable() bool { return s.cfg.IsEnabled() && s.trusted }

func (s *server) relist(gen int) {
	s.mu.Lock()
	c := s.client
	ok := gen == s.gen && c != nil
	s.mu.Unlock()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(s.m.ctx, s.cfg.StartupTimeout())
	defer cancel()
	if !s.m.beginServerWork() {
		return
	}
	notify := s.refreshTools(ctx, gen, c)
	if notify {
		s.m.publish(s.status())
	}
}

// refreshTools finishes resource work before status delivery, so callbacks
// can wait for Close without joining their own notification worker.
func (s *server) refreshTools(ctx context.Context, gen int, c *Client) bool {
	defer s.m.serverWork.Done()
	list, err := c.ListTools(ctx)
	if err != nil {
		return false
	}
	s.mu.Lock()
	if gen != s.gen || s.client != c {
		s.mu.Unlock()
		return false
	}
	s.tools = list
	s.mu.Unlock()
	return true
}

func (s *server) filtered() []Tool {
	var out []Tool
	for _, t := range s.tools {
		if len(s.cfg.AllowedTools) > 0 && !slices.Contains(s.cfg.AllowedTools, t.Name) {
			continue
		}
		if slices.Contains(s.cfg.DeniedTools, t.Name) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (s *server) status() ServerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ServerStatus{
		Name:      s.key.name,
		Scope:     s.key.scope,
		Folder:    s.key.folder,
		Transport: s.cfg.Transport(),
		State:     s.state,
		Error:     s.err,
		Restarts:  s.restarts,
		Tools:     []ToolStatus{},
	}
	if s.last != nil {
		st.Stderr = tailString(s.prevStderr+s.last.Stderr(), maxStatusStderr)
	}
	if s.state == StateReady {
		info := s.info
		st.Server = &info
		for _, t := range s.filtered() {
			st.Tools = append(st.Tools, ToolStatus{
				Name:        t.Name,
				Exposed:     exposedName(s.key.name, t.Name),
				Description: t.Description,
				ReadOnly:    t.Annotations.ReadOnly(),
				Destructive: t.Annotations.Destructive(),
			})
		}
	}
	return st
}

func (s *server) wrappers() []*mcpTool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != StateReady {
		return nil
	}
	var out []*mcpTool
	for _, t := range s.filtered() {
		out = append(out, &mcpTool{srv: s, tool: t, name: exposedName(s.key.name, t.Name)})
	}
	return out
}

func tailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}
