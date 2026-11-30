package mcp

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
)

func TestManagerCloseWaitsForReconciledServers(t *testing.T) {
	for _, name := range []string{"removed", "replaced"} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			next := map[string]ServerConfig{}
			if name == "replaced" {
				enabled := false
				next["fixture"] = ServerConfig{Command: "replacement", Enabled: &enabled}
			}
			writeJSON(t, GlobalPath(data), servers(next))
			synctest.Test(t, func(t *testing.T) {
				m := NewManager(data, nil)
				tr := &heldCloseTransport{started: make(chan struct{}), release: make(chan struct{})}
				c := &Client{tr: tr, done: make(chan struct{})}
				cfg := ServerConfig{Command: "original"}
				key := serverKey{scope: ScopeGlobal, name: "fixture"}
				s := newServer(m, key, cfg, signature(cfg), true)
				s.state, s.client = StateReady, c
				m.servers[key] = s
				defer func() {
					select {
					case <-tr.release:
					default:
						close(tr.release)
					}
					_ = c.Close()
					m.Close()
				}()
				m.syncScope(ScopeGlobal, "")
				synctest.Wait()
				select {
				case <-tr.started:
				default:
					t.Fatal("reconciliation did not start closing the old transport")
				}
				m.mu.Lock()
				current := m.servers[key]
				m.mu.Unlock()
				if current == s {
					t.Fatal("the old server is still active")
				}
				const closers = 3
				closed := make(chan struct{}, closers)
				for range closers {
					go func() { m.Close(); closed <- struct{}{} }()
				}
				synctest.Wait()
				if n := len(closed); n != 0 {
					t.Errorf("%d Close calls returned while the old transport was still closing", n)
				}
				close(tr.release)
				for range closers {
					<-closed
				}
				select {
				case <-c.Done():
				default:
					t.Fatal("the old client was not retired before Close returned")
				}
			})
		})
	}
}

func TestManagerCloseWaitsForRestartCleanup(t *testing.T) {
	data := t.TempDir()
	cfg := ServerConfig{Command: "fixture"}
	writeJSON(t, GlobalPath(data), servers(map[string]ServerConfig{"fixture": cfg}))
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(data, nil)
		tr := &heldCloseTransport{started: make(chan struct{}), release: make(chan struct{})}
		c := &Client{tr: tr, done: make(chan struct{})}
		key := serverKey{scope: ScopeGlobal, name: "fixture"}
		s := newServer(m, key, cfg, signature(cfg), true)
		s.state, s.client = StateReady, c
		m.servers[key] = s
		restarted := make(chan struct{})
		var restartErr error
		go func() {
			defer close(restarted)
			restartErr = m.Restart(ScopeGlobal, "", "fixture")
		}()
		defer func() {
			select {
			case <-tr.release:
			default:
				close(tr.release)
			}
			_ = c.Close()
			m.Close()
			<-restarted
		}()
		synctest.Wait()
		select {
		case <-tr.started:
		default:
			t.Fatal("Restart did not begin closing the old transport")
		}
		s.mu.Lock()
		current := s.client
		s.mu.Unlock()
		if current != nil {
			t.Fatal("Restart did not detach its old client")
		}
		const closers = 3
		closed := make(chan struct{}, closers)
		for range closers {
			go func() { m.Close(); closed <- struct{}{} }()
		}
		synctest.Wait()
		if n := len(closed); n != 0 {
			t.Errorf("%d Close calls returned before restart cleanup finished", n)
		}
		close(tr.release)
		for range closers {
			<-closed
		}
		<-restarted
		if restartErr != nil {
			t.Fatalf("Restart: %v", restartErr)
		}
		select {
		case <-c.Done():
		default:
			t.Fatal("restart's old client was not retired before Close returned")
		}
	})
}

// heldCloseTransport models transport cleanup that has started but has not
// finished. It owns no process or socket, so synctest can control the boundary.
type heldCloseTransport struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (t *heldCloseTransport) close() error {
	t.once.Do(func() { close(t.started); <-t.release })
	return nil
}

func (*heldCloseTransport) send(context.Context, []byte) error { return ErrClosed }
func (*heldCloseTransport) pid() int                           { return 0 }
func (*heldCloseTransport) setProtocolVersion(string)          {}
