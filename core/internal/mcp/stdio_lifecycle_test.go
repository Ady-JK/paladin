package mcp

import (
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"
)

func TestStdioCloseWaitsForProcessCleanup(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	synctest.Test(t, func(t *testing.T) {
		tr := &stdioTransport{stdin: write, exited: make(chan struct{}), cleaned: make(chan struct{})}
		// The leader has been reaped, but its process-group cleanup is still running.
		close(tr.exited)
		// Keep one caller: sync.Once's mutex waits are not durable for synctest.
		closed := make(chan error, 1)
		go func() { closed <- tr.close() }()
		synctest.Wait()
		if len(closed) != 0 {
			t.Error("Close returned before process cleanup finished")
		}
		// Release and join the caller even if the ordering assertion failed.
		close(tr.cleaned)
		if err := <-closed; err != nil {
			t.Error(err)
		}
	})
}

func TestStdioCloseRetainsExitTimeout(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	synctest.Test(t, func(t *testing.T) {
		// No process is attached: model a leader that never reports exit,
		// without sending signals to any real process or waiting in real time.
		tr := &stdioTransport{cmd: &exec.Cmd{}, stdin: write, exited: make(chan struct{}), cleaned: make(chan struct{})}
		start := time.Now()
		if err := tr.close(); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("exit timeout changed: %v", elapsed)
		}
	})
}

func TestStdioLogCallbackCanCloseTransport(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	ready := make(chan struct{})
	closed, failed := make(chan error, 1), make(chan error, 1)
	var tr *stdioTransport
	var err error
	tr, err = startStdio(ServerConfig{Command: "sh", Args: []string{"-c", "printf 'closing\\n' >&2; cat >/dev/null"}},
		func([]byte) {}, func(err error) { failed <- err }, func(string) {
			<-ready
			closed <- tr.close()
		})
	close(ready)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.close() })
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("log callback could not close its own transport")
	}
	select {
	case <-failed:
	case <-time.After(5 * time.Second):
		t.Fatal("process exit was not reported after cleanup")
	}
}
