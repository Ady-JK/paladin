package lsp

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestStaleFailureDoesNotRetireReplacementServer(t *testing.T) {
	m, ws := fakeManager(t)
	path := filepath.Join(ws, "a.fk")
	writeFile(t, path, "ERROR in the current document\n")
	spec, root, bin, ok := m.pick(ws, path, nil)
	if !ok {
		t.Fatal("fixture server was not selected")
	}
	old, err := m.get(spec, root, bin)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := old.waitReady(ctx); err != nil {
		t.Fatal(err)
	}
	old.stop()
	replacement, err := m.get(spec, root, bin)
	if err != nil {
		t.Fatal(err)
	}
	if replacement == old {
		t.Fatal("exited server was reused")
	}
	if err := replacement.waitReady(ctx); err != nil {
		t.Fatal(err)
	}
	m.markBroken(old, errors.New("late initialization failure"))
	m.mu.Lock()
	current := m.servers[key(spec.ID, root)]
	_, broken := m.broken[key(spec.ID, root)]
	m.mu.Unlock()
	if current != replacement || broken {
		t.Fatalf("stale failure replaced live ownership: current=%p replacement=%p broken=%v", current, replacement, broken)
	}
	if res := m.Diagnose(ctx, ws, path, nil); res.Server != spec.ID || res.Unavailable || res.Timedout || res.Errors != 1 {
		t.Fatalf("replacement no longer diagnoses: %+v", res)
	}
}

func TestStaleFailureDoesNotRewriteRemovedServerState(t *testing.T) {
	for _, mode := range []string{"absent", "cached", "closed"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager("")
			t.Cleanup(m.Close)
			old := &server{spec: Spec{ID: "fake"}, root: "workspace"}
			k := key(old.spec.ID, old.root)
			cached := brokenEntry{err: "original failure", until: time.Now().Add(time.Minute)}
			if mode == "cached" {
				m.broken[k] = cached
			}
			if mode == "closed" {
				m.Close()
			}
			m.markBroken(old, errors.New("late initialization failure"))
			m.mu.Lock()
			got, exists := m.broken[k]
			m.mu.Unlock()
			if mode == "cached" {
				if got != cached {
					t.Fatalf("stale failure rewrote cooldown: got %+v want %+v", got, cached)
				}
			} else if exists {
				t.Fatalf("stale failure added removed server state: %+v", got)
			}
		})
	}
}

func TestReadinessCancellationDoesNotMarkServerBroken(t *testing.T) {
	for _, mode := range []string{"cancelled", "parent deadline", "readiness deadline"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, ws := fakeManager(t)
				path := filepath.Join(ws, "a.fk")
				writeFile(t, path, "ERROR\n")
				spec, root, bin, ok := m.pick(ws, path, nil)
				if !ok {
					t.Fatal("fixture server was not selected")
				}
				// Hold readiness independently of the caller. Closing the
				// diagnostic's wait must not retire this reusable server.
				s := &server{spec: spec, root: root, cmd: &exec.Cmd{}, ready: make(chan struct{}),
					c: newConn(strings.NewReader(""), io.Discard, connOptions{}), exited: make(chan struct{})}
				m.servers[key(spec.ID, root)] = s
				defer func() { close(s.ready); close(s.exited); m.Close() }()
				ctx := context.Background()
				switch mode {
				case "cancelled":
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				case "parent deadline":
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Second)
					defer cancel()
				}
				res := m.Diagnose(ctx, ws, path, nil)
				if res.Server != spec.ID || !res.Timedout || res.Unavailable || res.Errors != 0 {
					t.Fatalf("readiness cancellation changed result: %+v", res)
				}
				m.mu.Lock()
				current := m.servers[key(spec.ID, root)]
				_, broken := m.broken[key(spec.ID, root)]
				m.mu.Unlock()
				if current != s || broken {
					t.Fatalf("cancelled readiness retired server: current=%p want=%p broken=%v", current, s, broken)
				}
				if reused, err := m.get(spec, root, bin); err != nil || reused != s {
					t.Fatalf("cancelled readiness prevented reuse: got=%p want=%p err=%v", reused, s, err)
				}
			})
		})
	}
}

func TestCloseWaitsForRemovedServers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(*Manager, *server)
	}{
		{"broken", func(m *Manager, s *server) { m.markBroken(s, errors.New("lost connection")) }},
		{"idle", func(m *Manager, _ *server) { m.stopIdle() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager("")
				// A closed transport does not mean cmd.Wait has returned. Keep
				// the process-exit signal open until Close is actually waiting.
				s := &server{spec: Spec{ID: "fake"}, root: "workspace", cmd: &exec.Cmd{},
					c: newConn(strings.NewReader(""), io.Discard, connOptions{}), ready: make(chan struct{}),
					exited: make(chan struct{}), lastUse: time.Now().Add(-2 * idleAfter)}
				close(s.ready) // this fixture models only outstanding process cleanup
				m.servers[key(s.spec.ID, s.root)] = s
				removed := make(chan struct{})
				go func() {
					defer close(removed)
					tc.remove(m, s)
				}()
				defer func() {
					select {
					case <-s.exited:
					default:
						close(s.exited)
					}
					m.Close()
					<-removed
				}()
				synctest.Wait()
				m.mu.Lock()
				_, active := m.servers[key(s.spec.ID, s.root)]
				m.mu.Unlock()
				if active {
					t.Fatal("server was not removed before shutdown")
				}
				const closers = 3
				closed := make(chan struct{}, closers)
				for range closers {
					go func() { m.Close(); closed <- struct{}{} }()
				}
				synctest.Wait()
				if n := len(closed); n != 0 {
					t.Errorf("%d Close calls returned before the removed server exited", n)
				}
				close(s.exited)
				for range closers {
					<-closed
				}
				<-removed
			})
		})
	}
}

func TestCloseWaitsForServerInitialization(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(*Manager, *server)
	}{
		{"active", nil},
		{"broken", func(m *Manager, s *server) { m.markBroken(s, errors.New("lost connection")) }},
		{"idle", func(m *Manager, _ *server) { m.stopIdle() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager("")
				s := &server{spec: Spec{ID: "fake"}, root: "workspace", cmd: &exec.Cmd{},
					c: newConn(strings.NewReader(""), io.Discard, connOptions{}), ready: make(chan struct{}),
					exited: make(chan struct{}), lastUse: time.Now().Add(-2 * idleAfter)}
				// Reaping the process releases initialization's RPC, but its
				// cleanup and ready publication can still be outstanding.
				close(s.exited)
				m.servers[key(s.spec.ID, s.root)] = s
				removed := make(chan struct{})
				go func() {
					defer close(removed)
					if tc.remove != nil {
						tc.remove(m, s)
					}
				}()
				defer func() {
					select {
					case <-s.ready:
					default:
						close(s.ready)
					}
					m.Close()
					<-removed
				}()
				synctest.Wait()
				const closers = 3
				closed := make(chan struct{}, closers)
				for range closers {
					go func() { m.Close(); closed <- struct{}{} }()
				}
				synctest.Wait()
				if n := len(closed); n != 0 {
					t.Errorf("%d Close calls returned before initialization finished", n)
				}
				close(s.ready)
				for range closers {
					<-closed
				}
				<-removed
			})
		})
	}
}

func TestCloseReleasesPendingInitialization(t *testing.T) {
	m, ws := fakeManager(t, "FAKE_INIT_PENDING=1")
	path := filepath.Join(ws, "a.fk")
	writeFile(t, path, "clean fixture document\n")
	spec, root, bin, ok := m.pick(ws, path, nil)
	if !ok {
		t.Fatal("fixture server was not selected")
	}
	s, err := m.get(spec, root, bin)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		s.c.mu.Lock()
		started := len(s.c.pending) != 0
		s.c.mu.Unlock()
		if started {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("initialization did not register its pending RPC")
		case <-tick.C:
		}
	}
	m.Close()
	select {
	case <-s.ready:
	default:
		t.Fatal("Close returned before initialization completed")
	}
	if s.initErr == nil {
		t.Fatal("unanswered initialization did not report its transport closure")
	}
	s.c.mu.Lock()
	pending := len(s.c.pending)
	s.c.mu.Unlock()
	if pending != 0 {
		t.Fatalf("Close left %d initialization calls registered", pending)
	}
}
