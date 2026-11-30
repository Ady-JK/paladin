package codex

import (
	"context"
	"strings"
	"sync"
	"time"
)

const modelCacheTTL = 10 * time.Minute

// Status is what the UI needs to offer Codex: whether the CLI works, who is
// signed in and which models it can run.
type Status struct {
	Installed bool    `json:"installed"`
	Version   string  `json:"version,omitempty"`
	LoggedIn  bool    `json:"loggedIn"`
	Account   string  `json:"account,omitempty"`
	Models    []Model `json:"models"`
	// Permissions are the permission presets Codex accepts on this machine.
	Permissions []string `json:"permissions"`
	Error       string   `json:"error,omitempty"`
}

// Manager owns the shared app-server process, starting it on first use and
// again after it dies.
type Manager struct {
	mu     sync.Mutex
	client *Client
	// startGate admits one startup while letting queued callers cancel. It is
	// initialized under mu so the zero Manager remains usable.
	startGate chan struct{}
	// Close invalidates an in-progress start without waiting for its I/O or
	// preventing a later caller from starting the manager again.
	generation uint64
	// startedAt, coolUntil and lastErr back off after a start that failed or
	// a process that died right away.
	startedAt time.Time
	coolUntil time.Time
	lastErr   error

	models   []Model
	modelsAt time.Time
}

// NewManager builds a manager; nothing starts until a Client is asked for.
func NewManager() *Manager { return &Manager{} }

// startCooldown is how long a failed or short-lived app-server is left alone
// before another start is tried.
const (
	startCooldown = 5 * time.Second
	youngProcess  = 10 * time.Second
)

// live returns the running client, noting a process that died young.
func (m *Manager) live() *Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client == nil {
		return nil
	}
	select {
	case <-m.client.Done():
		if time.Since(m.startedAt) < youngProcess {
			m.coolUntil, m.lastErr = time.Now().Add(startCooldown), m.client.Err()
		}
		m.client = nil
		return nil
	default:
		return m.client
	}
}

// Client returns the live app-server, starting it when needed.
func (m *Manager) Client(ctx context.Context) (*Client, error) {
	if c := m.live(); c != nil {
		return c, nil
	}
	m.mu.Lock()
	if m.startGate == nil {
		m.startGate = make(chan struct{}, 1)
	}
	gate := m.startGate
	m.mu.Unlock()
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Cancellation can race the previous startup releasing its token.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c := m.live(); c != nil {
		return c, nil // another caller started it while this one waited
	}
	m.mu.Lock()
	if time.Now().Before(m.coolUntil) && m.lastErr != nil {
		err := m.lastErr
		m.mu.Unlock()
		return nil, err
	}
	generation := m.generation
	m.mu.Unlock()
	bin, err := FindBinary()
	if err != nil {
		return nil, err
	}
	c, err := Start(ctx, bin)
	m.mu.Lock()
	if err != nil {
		m.coolUntil, m.lastErr = time.Now().Add(startCooldown), err
		m.mu.Unlock()
		return nil, err
	}
	if generation != m.generation {
		m.mu.Unlock()
		c.Close()
		return nil, ErrClosed
	}
	m.client, m.startedAt = c, time.Now()
	m.mu.Unlock()
	return c, nil
}

// Live returns the app-server if one is running, and never starts one.
func (m *Manager) Live() *Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client == nil {
		return nil
	}
	select {
	case <-m.client.Done():
		return nil
	default:
		return m.client
	}
}

// Close stops the app-server and invalidates a pending start without waiting
// for it. A later Client call may start another app-server.
func (m *Manager) Close() {
	m.mu.Lock()
	m.generation++
	c := m.client
	m.client = nil
	m.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

// Models lists the models Codex offers (cached for a few minutes).
func (m *Manager) Models(ctx context.Context) ([]Model, error) {
	m.mu.Lock()
	if len(m.models) > 0 && time.Since(m.modelsAt) < modelCacheTTL {
		out := append([]Model(nil), m.models...)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()
	c, err := m.Client(ctx)
	if err != nil {
		return nil, err
	}
	models, err := c.Models(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.models, m.modelsAt = models, time.Now()
	m.mu.Unlock()
	return models, nil
}

// Status reports whether Codex is usable. It never fails: problems are
// carried in Error so the UI can explain them.
func (m *Manager) Status(ctx context.Context) Status {
	if _, err := FindBinary(); err != nil {
		return Status{Models: []Model{}, Permissions: []string{}, Error: err.Error()}
	}
	st := Status{Installed: true, Models: []Model{}, Permissions: []string{}}
	c, err := m.Client(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	if fields := strings.Fields(c.Info.UserAgent); len(fields) > 0 {
		st.Version = strings.TrimPrefix(fields[0], "paladin/")
	}
	var acct struct {
		Account *struct {
			Type  string `json:"type"`
			Email string `json:"email"`
		} `json:"account"`
		RequiresOpenaiAuth bool `json:"requiresOpenaiAuth"`
	}
	if err := c.Call(ctx, "account/read", map[string]any{"refreshToken": false}, &acct); err != nil {
		st.Error = err.Error()
		return st
	}
	if acct.Account != nil {
		st.LoggedIn = true
		st.Account = acct.Account.Email
		if st.Account == "" {
			st.Account = acct.Account.Type
		}
	} else if !acct.RequiresOpenaiAuth {
		st.LoggedIn = true
	}
	if !st.LoggedIn {
		st.Error = "Codex is not signed in: run `codex login` in a terminal"
		return st
	}
	models, err := m.Models(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Models = models
	st.Permissions = c.Requirements().Presets()
	return st
}
