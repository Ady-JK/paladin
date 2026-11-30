package mcp

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestManagerCloseWaitsForToolRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager("", nil)
		tr := &heldRefreshTransport{started: make(chan struct{}), release: make(chan struct{})}
		c := &Client{tr: tr, done: make(chan struct{}), pending: map[string]chan response{}}
		key := serverKey{scope: ScopeGlobal, name: "fixture"}
		s := newServer(m, key, ServerConfig{URL: "http://fixture.invalid"}, "fixture", true)
		s.state, s.client = StateReady, c
		m.servers[key] = s
		refreshed := make(chan struct{})
		go func() { s.relist(s.gen); close(refreshed) }()
		defer func() {
			select {
			case <-tr.release:
			default:
				close(tr.release)
			}
			m.Close()
			<-refreshed
		}()
		synctest.Wait()
		select {
		case <-tr.started:
		default:
			t.Fatal("refresh did not begin its tool-list request")
		}
		const closers = 3
		closed := make(chan struct{}, closers)
		for range closers {
			go func() { m.Close(); closed <- struct{}{} }()
		}
		synctest.Wait()
		if n := len(closed); n != 0 {
			t.Errorf("%d Close calls returned before tool refresh finished", n)
		}
		close(tr.release)
		for range closers {
			<-closed
		}
		<-refreshed
	})
}

func TestManagerToolRefreshCallbackCanWaitForClose(t *testing.T) {
	url := startupServer(t, func(w http.ResponseWriter, request wireMessage) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`, request.ID)
	}, nil)
	var m *Manager
	var armed atomic.Bool
	var once sync.Once
	closed, result := make(chan struct{}), make(chan bool, 1)
	m = NewManager(t.TempDir(), func(s ServerStatus) {
		if armed.Load() && s.State == StateReady {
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
	writeJSON(t, GlobalPath(m.dataDir), servers(map[string]ServerConfig{"fixture": {URL: url}}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.Tools(ctx, "")
	m.mu.Lock()
	s := m.servers[serverKey{scope: ScopeGlobal, name: "fixture"}]
	m.mu.Unlock()
	s.mu.Lock()
	gen, ready := s.gen, s.state == StateReady
	s.mu.Unlock()
	if !ready {
		t.Fatal("initial server did not become ready")
	}
	armed.Store(true)
	refreshed := make(chan struct{})
	go func() { s.relist(gen); close(refreshed) }()
	t.Cleanup(func() {
		m.Close()
		select {
		case <-refreshed:
		case <-time.After(5 * time.Second):
			t.Error("tool refresh did not finish during cleanup")
		}
	})
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("tool-refresh callback could not wait for Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool refresh did not publish its status")
	}
}

// A transport can be closing while a send is still returning. Keep the send
// gated independently of close to verify the manager joins its refresh work.
type heldRefreshTransport struct{ started, release chan struct{} }

func (t *heldRefreshTransport) send(ctx context.Context, _ []byte) error {
	close(t.started)
	<-t.release
	return ctx.Err()
}

func (*heldRefreshTransport) close() error              { return nil }
func (*heldRefreshTransport) pid() int                  { return 0 }
func (*heldRefreshTransport) setProtocolVersion(string) {}
