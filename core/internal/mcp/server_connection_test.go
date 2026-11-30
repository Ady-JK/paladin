package mcp

import (
	"errors"
	"testing"
	"testing/synctest"
)

func TestConnectionWatcherWaitsForItsClientAndRejectsSupersededExits(t *testing.T) {
	for _, tc := range []struct {
		name          string
		generation    int
		currentClient bool
		wantFailure   bool
	}{
		{"current", 7, true, true},
		{"old generation", 8, true, false},
		{"replaced client", 7, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log statusLog
				m := NewManager("", log.add)
				watched := &Client{done: make(chan struct{})}
				current := watched
				if !tc.currentClient {
					current = &Client{done: make(chan struct{})}
				}
				s := newServer(m, serverKey{scope: ScopeGlobal, name: "fixture"}, ServerConfig{Command: "fixture"}, "fixture", true)
				s.gen, s.state, s.client = tc.generation, StateReady, current
				done := make(chan struct{})
				go func() { s.watch(7, watched); close(done) }()
				defer func() {
					watched.fail(ErrClosed)
					<-done
					m.Close()
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Fatal("watcher finished before its client's lifetime ended")
				default:
				}
				if states := log.states("fixture"); len(states) != 0 {
					t.Fatalf("watcher published before client exit: %v", states)
				}
				watched.fail(errors.New("fixture disconnected"))
				<-done
				states := log.states("fixture")
				if tc.wantFailure {
					if s.client != nil || s.state != StateFailed || !s.crashed || s.err != "fixture disconnected" || len(s.crashes) != 1 {
						t.Fatalf("current exit: client=%p state=%s crashed=%t error=%q crashes=%v", s.client, s.state, s.crashed, s.err, s.crashes)
					}
					if len(states) != 1 || states[0] != StateFailed {
						t.Fatalf("current-exit status: %v", states)
					}
				} else if s.client != current || s.state != StateReady || s.crashed || s.err != "" || len(s.crashes) != 0 || len(states) != 0 {
					t.Fatalf("superseded exit changed current state: client=%p state=%s crashed=%t error=%q crashes=%v events=%v", s.client, s.state, s.crashed, s.err, s.crashes, states)
				}
			})
		})
	}
}

func TestConnectionWatcherFailureCallbackCanCloseManager(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m *Manager
		called := false
		m = NewManager("", func(status ServerStatus) {
			if status.State == StateFailed {
				m.Close()
				called = true
			}
		})
		c := &Client{done: make(chan struct{})}
		key := serverKey{scope: ScopeGlobal, name: "fixture"}
		s := newServer(m, key, ServerConfig{Command: "fixture"}, "fixture", true)
		s.state, s.client = StateReady, c
		m.servers[key] = s
		done := make(chan struct{})
		go func() { s.watch(0, c); close(done) }()
		defer m.Close()
		c.fail(errors.New("fixture disconnected"))
		<-done
		if !called {
			t.Fatal("failure callback did not finish closing the manager")
		}
	})
}
