package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeBin(t *testing.T, body string) (bin, counter string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	// These absolute script fixtures need no login-shell discovery. Loading
	// user profiles can consume the readiness gate's entire timeout.
	oldShellPATH := shellPATH
	shellPATH = func() string { return "" }
	t.Cleanup(func() { shellPATH = oldShellPATH })
	dir := t.TempDir()
	counter = filepath.Join(dir, "starts")
	bin = filepath.Join(dir, "codex")
	// Only a real app-server start counts; the binary is also probed with --version.
	script := "#!/bin/sh\nif [ \"$1\" = app-server ]; then echo x >> " + counter + "; " + body + "; else echo codex-cli 0.0.0; fi\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PALADIN_CODEX_BIN", bin)
	return bin, counter
}

func starts(t *testing.T, counter string) int {
	data, _ := os.ReadFile(counter)
	return strings.Count(string(data), "x")
}

// A broken app-server is not respawned on every call: status polling would
// otherwise start a process per poll.
func TestManagerBacksOffAfterAFailedStart(t *testing.T) {
	_, counter := fakeBin(t, "exit 1")
	m := NewManager()
	for i := 0; i < 4; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if _, err := m.Client(ctx); err == nil {
			t.Fatal("a broken app-server started")
		}
		cancel()
	}
	if n := starts(t, counter); n != 1 {
		t.Fatalf("the app-server was started %d times", n)
	}
}

// Asking whether an app-server is live (and closing the manager) never waits
// for another caller's slow start.
func TestManagerLiveAndCloseDoNotWaitForAStart(t *testing.T) {
	_, counter := fakeBin(t, "sleep 30")
	m := NewManager()
	ctx, cancel := context.WithCancel(context.Background())
	startDone := make(chan struct{})
	var startErr error
	go func() {
		var client *Client
		client, startErr = m.Client(ctx)
		if client != nil {
			client.Close()
		}
		close(startDone)
	}()
	closeDone := make(chan struct{})
	checkingClose := false
	t.Cleanup(func() {
		cancel()
		select {
		case <-startDone:
			if !errors.Is(startErr, context.Canceled) {
				t.Errorf("cancelled startup = %v", startErr)
			}
		case <-time.After(5 * time.Second):
			t.Error("startup caller did not finish after cancellation")
		}
		if checkingClose {
			select {
			case <-closeDone:
			case <-time.After(5 * time.Second):
				t.Error("Live/Close caller did not finish after startup cancellation")
			}
		}
	})
	// Observe the child starting instead of assuming it has started after a sleep.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for starts(t, counter) == 0 {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("the app-server did not start")
		}
	}
	select {
	case <-startDone:
		t.Fatalf("startup finished before the Live/Close check: %v", startErr)
	default:
	}
	var live *Client
	checkingClose = true
	go func() { live = m.Live(); m.Close(); close(closeDone) }()
	select {
	case <-closeDone:
		if live != nil {
			t.Fatal("Live returned a client before initialization completed")
		}
	case <-time.After(time.Second):
		t.Fatal("Live/Close waited for a start in progress")
	}
}
