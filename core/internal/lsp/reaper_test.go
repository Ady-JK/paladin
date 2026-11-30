package lsp

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestCloseJoinsReaper(t *testing.T) {
	for _, mode := range []string{"immediate", "idle", "after tick"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager("")
				defer m.Close()
				if mode != "immediate" {
					synctest.Wait()
				}
				if mode == "after tick" {
					time.Sleep(time.Minute)
					synctest.Wait()
				}
				m.Close()
				select {
				case <-m.reaperDone:
				default:
					t.Error("Close returned before the reaper finished and stopped its ticker")
				}
				m.Close()
			})
		})
	}
}

func TestCloseDuringReaperCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager("")
		s := &server{spec: Spec{ID: "fake"}, root: "workspace", cmd: &exec.Cmd{},
			c: newConn(strings.NewReader(""), io.Discard, connOptions{}), ready: make(chan struct{}),
			exited: make(chan struct{})}
		close(s.exited)
		release := sync.OnceFunc(func() { close(s.ready) })
		defer func() { release(); m.Close() }()
		k := key(s.spec.ID, s.root)
		m.mu.Lock()
		m.servers[k] = s
		m.mu.Unlock()
		synctest.Wait()
		// Keep the actual one-minute cadence, then hold the reaper inside
		// registered cleanup after it has removed the exited server.
		time.Sleep(time.Minute - time.Nanosecond)
		synctest.Wait()
		m.mu.Lock()
		before := m.servers[k]
		m.mu.Unlock()
		if before != s {
			t.Fatal("reaper ran before its one-minute tick")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		m.mu.Lock()
		after := m.servers[k]
		m.mu.Unlock()
		if after != nil {
			t.Fatal("reaper did not remove the exited server on its tick")
		}
		const closers = 3
		closed := make(chan struct{}, closers)
		for range closers {
			go func() { m.Close(); closed <- struct{}{} }()
		}
		synctest.Wait()
		if n := len(closed); n != 0 {
			t.Errorf("%d Close calls returned during reaper cleanup", n)
		}
		m.mu.Lock()
		sealed := m.closed
		m.mu.Unlock()
		if !sealed || !errors.Is(m.ctx.Err(), context.Canceled) {
			t.Error("Close did not seal admission and cancel warm-ups before joining the reaper")
		}
		release()
		for range closers {
			<-closed
		}
		select {
		case <-m.reaperDone:
		default:
			t.Error("concurrent Close returned before reaper completion")
		}
	})
}
