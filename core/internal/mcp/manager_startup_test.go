package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagerCloseWaitsForStartingConnectionCleanup(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(fmt.Sprintf("removed=%t", removed), func(t *testing.T) {
			checkStartingConnectionCleanup(t, removed)
		})
	}
}

func checkStartingConnectionCleanup(t *testing.T, removeEntry bool) {
	t.Helper()
	listed, deleting, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	url := startupServer(t, func(w http.ResponseWriter, _ wireMessage) {
		w.WriteHeader(http.StatusAccepted) // leave tools/list waiting for its RPC reply
		close(listed)
	}, func() { close(deleting); <-release })
	m := NewManager(t.TempDir(), nil)
	writeJSON(t, GlobalPath(m.dataDir), servers(map[string]ServerConfig{"fixture": {URL: url}}))
	m.StartGlobal()
	m.mu.Lock()
	s := m.servers[serverKey{scope: ScopeGlobal, name: "fixture"}]
	m.mu.Unlock()
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	var closed [3]chan struct{}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		m.Close()
		for _, done := range closed {
			if done == nil {
				continue
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Close caller did not finish during cleanup")
			}
		}
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Error("connection worker did not finish during cleanup")
		}
	})
	select {
	case <-listed:
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not reach tools/list")
	}
	if removeEntry {
		if err := m.SetConfig(ScopeGlobal, "", `{"mcpServers":{}}`); err != nil {
			t.Fatal(err)
		}
	}
	for i := range closed {
		closed[i] = make(chan struct{})
		go func() { m.Close(); close(closed[i]) }()
	}
	select {
	case <-deleting:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled startup did not begin transport cleanup")
	}
	for i, done := range closed {
		select {
		case <-done:
			t.Errorf("Close caller %d returned before startup cleanup finished", i)
		case <-time.After(50 * time.Millisecond):
		}
	}
	close(release)
	for _, done := range closed {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not finish after transport cleanup was released")
		}
	}
}

func TestManagerRefusesConnectionStartDuringClose(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	key := serverKey{scope: ScopeGlobal, name: "fixture"}
	cfg := ServerConfig{URL: "http://127.0.0.1:1"}
	s := newServer(m, key, cfg, signature(cfg), true)
	m.servers[key] = s
	closed := make(chan struct{})
	t.Cleanup(m.Close)
	s.mu.Lock()
	go func() { m.Close(); close(closed) }()
	var ready chan struct{}
	func() {
		defer s.mu.Unlock()
		select {
		case <-m.ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not cancel the manager")
		}
		// Model an ensure caller that already holds the server lock. Close
		// has sealed manager admission, but remove is still waiting on us.
		ready = s.startLocked()
	}()
	if ready != nil {
		t.Error("a connection attempt started after manager shutdown began")
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("late connection attempt did not finish")
		}
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not finish after releasing the server lock")
	}
}

func TestManagerReadyCallbackCanWaitForClose(t *testing.T) {
	listGate := make(chan struct{})
	url := startupServer(t, func(w http.ResponseWriter, request wireMessage) {
		<-listGate
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`, request.ID)
	}, nil)
	var m *Manager
	var once sync.Once
	closed, result := make(chan struct{}), make(chan bool, 1)
	m = NewManager(t.TempDir(), func(s ServerStatus) {
		if s.State == StateReady {
			once.Do(func() {
				go func() { m.Close(); close(closed) }()
				// A watchdog lets even a self-joining regression release the
				// callback and clean up, rather than wedging the test process.
				select {
				case <-closed:
					result <- true
				case <-time.After(2 * time.Second):
					result <- false
				}
			})
		}
	})
	t.Cleanup(m.Close)
	writeJSON(t, GlobalPath(m.dataDir), servers(map[string]ServerConfig{"fixture": {URL: url}}))
	m.StartGlobal()
	close(listGate) // starting callbacks have returned before readiness can publish
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("ready callback could not wait for Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ready callback did not run")
	}
}

func TestManagerRestartStartingCallbackCanWaitForClose(t *testing.T) {
	restartListGate := make(chan struct{})
	var listings atomic.Int32
	url := startupServer(t, func(w http.ResponseWriter, request wireMessage) {
		if listings.Add(1) > 1 {
			<-restartListGate // keep restart in Starting until its callback runs
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`, request.ID)
	}, nil)
	var m *Manager
	var armed atomic.Bool
	var once sync.Once
	closed, result := make(chan struct{}), make(chan bool, 1)
	m = NewManager(t.TempDir(), func(s ServerStatus) {
		if armed.Load() && s.State == StateStarting {
			once.Do(func() {
				go func() { m.Close(); close(closed) }()
				select {
				case <-closed:
					result <- true
				case <-time.After(2 * time.Second):
					result <- false
				}
			})
		}
	})
	t.Cleanup(m.Close)
	t.Cleanup(func() { close(restartListGate) })
	writeJSON(t, GlobalPath(m.dataDir), servers(map[string]ServerConfig{"fixture": {URL: url}}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.Tools(ctx, "")
	if st := m.Status(""); len(st) != 1 || st[0].State != StateReady {
		t.Fatalf("initial server did not become ready: %v", st)
	}
	armed.Store(true)
	if err := m.Restart(ScopeGlobal, "", "fixture"); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("restart's starting callback could not wait for Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restart did not publish its starting state")
	}
}

// startupServer provides a real local MCP session while each test controls
// its initial listing and session deletion. Cleanup releases held handlers first.
func startupServer(t *testing.T, list func(http.ResponseWriter, wireMessage), remove func()) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if remove != nil {
				remove()
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request wireMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode MCP request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch request.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "startup-fixture")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"startup-fixture"}}}`, request.ID)
		case "tools/list":
			list(w, request)
		case "notifications/initialized", "notifications/cancelled":
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
