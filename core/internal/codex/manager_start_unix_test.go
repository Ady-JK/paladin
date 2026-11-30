//go:build unix

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func gatedManagerBinary(t *testing.T) (ready, gate, pidPath, counter string) {
	t.Helper()
	dir := t.TempDir()
	ready, gate, pidPath = filepath.Join(dir, "ready"), filepath.Join(dir, "gate"), filepath.Join(dir, "pid")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	body := "echo $$ > " + quote(pidPath) + `
IFS= read -r request
printf ready > ` + quote(ready) + `
while [ ! -f ` + quote(gate) + ` ]; do sleep 0.01; done
printf '%s\n' '{"id":1,"result":{"userAgent":"fake/1.0"}}'
while IFS= read -r request; do
  case "$request" in
    *'"method":"configRequirements/read"'*) printf '%s\n' '{"id":2,"result":{}}' ;;
  esac
done`
	_, counter = fakeBin(t, body)
	return ready, gate, pidPath, counter
}

func waitForManagerInitialize(t *testing.T, ready string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("startup did not reach the initialize reply gate")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestManagerDiscardsSuccessfulStartAfterClose(t *testing.T) {
	ready, gate, pidPath, counter := gatedManagerBinary(t)
	m := NewManager()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var client *Client
	var startErr error
	started := make(chan struct{})
	closed := make(chan struct{})
	closing := false
	t.Cleanup(func() {
		cancel()
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
		select {
		case <-started:
			if client != nil {
				client.Close()
			}
		case <-time.After(5 * time.Second):
			t.Error("startup caller did not finish during cleanup")
		}
		if closing {
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Error("Close caller did not finish during cleanup")
			}
		}
		m.Close()
	})
	go func() {
		client, startErr = m.Client(ctx)
		close(started)
	}()
	waitForManagerInitialize(t, ready)
	pidData, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidData)))
	if err != nil {
		t.Fatal(err)
	}
	closing = true
	go func() { m.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close waited for the pending initialize reply")
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not finish after the initialize reply")
	}
	if client != nil || !errors.Is(startErr, ErrClosed) || m.Live() != nil {
		t.Fatalf("startup survived Close: client=%p err=%v live=%p", client, startErr, m.Live())
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := process.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
			break
		}
		if err != nil {
			t.Fatalf("checking the late startup process: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("discarded startup left its app-server process alive")
		}
		time.Sleep(time.Millisecond)
	}
	// Close remains a reusable reset. The obsolete successful attempt must not
	// publish a client or impose the failed-start cooldown on a later caller.
	fresh, err := m.Client(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Call(ctx, "configRequirements/read", nil, nil); err != nil {
		t.Fatalf("manager could not start a usable replacement: %v", err)
	}
	if m.Live() != fresh || starts(t, counter) != 2 {
		t.Fatalf("replacement ownership changed: live=%p starts=%d", m.Live(), starts(t, counter))
	}
}

func TestManagerStartupWaitHonorsCancellation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deadline bool
		zero     bool
	}{{"cancel", false, false}, {"deadline", true, false}, {"zero value", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ready, gate, _, counter := gatedManagerBinary(t)
			var zero Manager
			m := NewManager()
			if tc.zero {
				m = &zero
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			cancels := []context.CancelFunc{cancel}
			ownerDone := make(chan struct{})
			callers := []<-chan struct{}{ownerDone}
			var owner, waiter, shared *Client
			t.Cleanup(func() {
				for _, cancel := range cancels {
					cancel()
				}
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Error(err)
				}
				joined := true
				for _, done := range callers {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						joined = false
						t.Error("startup caller did not finish during cleanup")
					}
				}
				if joined {
					for _, client := range []*Client{owner, waiter, shared} {
						if client != nil {
							client.Close()
						}
					}
				}
				m.Close()
			})
			var ownerErr error
			go func() { owner, ownerErr = m.Client(ctx); close(ownerDone) }()
			waitForManagerInitialize(t, ready)
			waitCtx, waitCancel := context.WithCancel(ctx)
			wantErr := context.Canceled
			if tc.deadline {
				waitCancel()
				waitCtx, waitCancel = context.WithTimeout(ctx, 100*time.Millisecond)
				wantErr = context.DeadlineExceeded
			}
			cancels = append(cancels, waitCancel)
			var waitErr error
			waitDone := make(chan struct{})
			callers = append(callers, waitDone)
			go func() { waiter, waitErr = m.Client(waitCtx); close(waitDone) }()
			if !tc.deadline {
				waitCancel()
			}
			select {
			case <-waitDone:
			case <-time.After(time.Second):
				t.Fatal("cancelled waiter stayed blocked behind another caller's initialize")
			}
			if waiter != nil || !errors.Is(waitErr, wantErr) {
				t.Fatalf("cancelled waiter: client=%p err=%v, want %v", waiter, waitErr, wantErr)
			}
			select {
			case <-ownerDone:
				t.Fatalf("waiter cancellation ended the independent startup: %v", ownerErr)
			default:
			}
			// A valid queued caller still shares the owner's one process after
			// initialization, even though another waiter has left the queue.
			var sharedErr error
			sharedDone := make(chan struct{})
			callers = append(callers, sharedDone)
			go func() { shared, sharedErr = m.Client(ctx); close(sharedDone) }()
			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, done := range []<-chan struct{}{ownerDone, sharedDone} {
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("valid startup caller did not finish after the initialize reply")
				}
			}
			if ownerErr != nil || sharedErr != nil || owner == nil || shared != owner || m.Live() != owner || starts(t, counter) != 1 {
				t.Fatalf("shared startup changed: owner=%p/%v shared=%p/%v starts=%d", owner, ownerErr, shared, sharedErr, starts(t, counter))
			}
			if err := owner.Call(ctx, "configRequirements/read", nil, nil); err != nil {
				t.Fatalf("waiter cancellation left the shared client unusable: %v", err)
			}
		})
	}
}
