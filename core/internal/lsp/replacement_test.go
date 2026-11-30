package lsp

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReplacementRetirementIsJoinedByClose(t *testing.T) {
	m, ws := fakeManager(t)
	path := filepath.Join(ws, "a.fk")
	writeFile(t, path, "ERROR in replacement document\n")
	spec, root, bin, ok := m.pick(ws, path, nil)
	if !ok {
		t.Fatal("fixture server was not selected")
	}
	// Process exit can precede initialization's completion publication. Hold
	// that cleanup while a new server takes over the same project key.
	old := &server{spec: spec, root: root, cmd: &exec.Cmd{}, ready: make(chan struct{}),
		c: newConn(strings.NewReader(""), io.Discard, connOptions{}), exited: make(chan struct{})}
	close(old.exited)
	m.mu.Lock()
	m.servers[key(spec.ID, root)] = old
	m.mu.Unlock()
	release := sync.OnceFunc(func() { close(old.ready) })
	defer func() { release(); old.stop() }()
	replacement, err := m.get(spec, root, bin)
	if err != nil {
		t.Fatal(err)
	}
	if replacement == old {
		t.Fatal("exited server was reused")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := replacement.waitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if res := m.Diagnose(ctx, ws, path, nil); res.Server != spec.ID || res.Unavailable || res.Timedout || res.Errors != 1 {
		t.Fatalf("replacement could not diagnose while old cleanup was pending: %+v", res)
	}
	const closers = 3
	closed := make(chan struct{}, closers)
	for range closers {
		go func() { m.Close(); closed <- struct{}{} }()
	}
	// Observe real replacement process exit before checking the held old
	// cleanup. Shutdown must account for both generations of the same key.
	select {
	case <-replacement.exited:
	case <-ctx.Done():
		t.Fatal("replacement process did not exit during Close")
	}
	remaining := closers
	check := time.NewTimer(100 * time.Millisecond)
	defer check.Stop()
	select {
	case <-closed:
		remaining--
		t.Error("Close returned before the replaced server finished cleanup")
	case <-check.C:
	}
	release()
	for range remaining {
		select {
		case <-closed:
		case <-ctx.Done():
			t.Fatal("Close did not finish after replaced-server cleanup was released")
		}
	}
}

func TestFailedReplacementKeepsExitedServerOwned(t *testing.T) {
	for _, mode := range []string{"cached failure", "spawn failure"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager("")
			t.Cleanup(m.Close)
			spec := Spec{ID: "fake", Command: []string{"missing-lsp"}}
			root := t.TempDir()
			old := &server{spec: spec, root: root, cmd: &exec.Cmd{}, ready: make(chan struct{}),
				c: newConn(strings.NewReader(""), io.Discard, connOptions{}), exited: make(chan struct{}),
				errOut: &capped{max: 1024}}
			old.errOut.buf.WriteString("original server stderr")
			close(old.ready)
			close(old.exited)
			k := key(spec.ID, root)
			m.mu.Lock()
			m.servers[k] = old
			if mode == "cached failure" {
				m.broken[k] = brokenEntry{err: "cached startup failure", until: time.Now().Add(time.Minute)}
			}
			m.mu.Unlock()
			got, err := m.get(spec, root, filepath.Join(root, "missing-lsp"))
			if got != nil || err == nil {
				t.Fatalf("failed replacement returned server=%p err=%v", got, err)
			}
			if mode == "cached failure" && err.Error() != "cached startup failure" {
				t.Fatalf("cached error changed: %v", err)
			}
			if mode == "spawn failure" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("spawn error changed: %v", err)
			}
			m.mu.Lock()
			current := m.servers[k]
			m.mu.Unlock()
			if current != old {
				t.Fatalf("failed replacement dropped original ownership: got=%p want=%p", current, old)
			}
			status := m.Status()
			if len(status) != 1 || status[0].State != "failed" || status[0].PID != 0 || status[0].Error != "original server stderr" {
				t.Fatalf("failed replacement changed existing status: %+v", status)
			}
		})
	}
}
