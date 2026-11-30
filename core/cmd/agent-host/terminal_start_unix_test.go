//go:build unix

package main

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestTerminalCloseAllCoversAnInFlightStart(t *testing.T) {
	dir := terminalFixture(t, "trap '' HUP\nexec sleep 60\n")
	events := make(chan terminalEvent, 16)
	exited := make(chan struct{})
	hub := newTerminalHub(func(event terminalEvent) {
		events <- event
		if event.Event == "terminal/exit" {
			close(exited)
		}
	})
	type process struct {
		cmd  *exec.Cmd
		file *os.File
	}
	launched := make(chan process, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	startPTY := hub.startPTY
	hub.startPTY = func(cmd *exec.Cmd, size *pty.Winsize) (*os.File, error) {
		file, err := startPTY(cmd, size)
		if err != nil {
			return nil, err
		}
		launched <- process{cmd, file}
		<-release // Hold publication after the real PTY process has started.
		return file, nil
	}
	type result struct {
		id  string
		err error
	}
	returned := make(chan result, 1)
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		id, err := hub.start("session", dir, 80, 24)
		returned <- result{id, err}
	}()
	var pending process
	t.Cleanup(func() {
		unblock()
		select {
		case <-startDone:
		case <-time.After(5 * time.Second):
			t.Error("terminal startup did not return during cleanup")
		}
		hub.closeAll()
		if pending.cmd == nil {
			return
		}
		// This fixture execs sleep without children; retire it independently
		// if publication or hub cleanup regresses.
		_ = pending.cmd.Process.Kill()
		_ = pending.file.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Error("terminal reader did not finish during cleanup")
		}
	})
	select {
	case pending = <-launched:
	case result := <-returned:
		t.Fatalf("terminal start returned before the held launch: %+v", result)
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not reach its held launch")
	}
	if err := syscall.Kill(pending.cmd.Process.Pid, 0); err != nil {
		t.Fatalf("terminal exited before close-all: %v", err)
	}
	closed := make(chan struct{})
	go func() { hub.closeAll(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("close-all waited for an in-flight PTY launch")
	}
	unblock()
	select {
	case result := <-returned:
		if result.err != nil || result.id == "" {
			t.Fatalf("racing terminal start changed its response: %+v", result)
		}
		waitTerminalExits(t, hub, events, map[string]*terminalProcess{
			result.id: {sessionID: "session", cmd: pending.cmd},
		})
	case <-time.After(5 * time.Second):
		t.Fatal("terminal start did not return after launch was released")
	}
}

func TestTerminalCanStartAfterCloseAll(t *testing.T) {
	dir := terminalFixture(t, "exec sleep 60\n")
	events := make(chan terminalEvent, 16)
	hub := newTerminalHub(func(event terminalEvent) { events <- event })
	t.Cleanup(hub.closeAll)
	hub.closeAll()
	id, entry := startFixtureTerminal(t, hub, dir, "session")
	hub.closeAll()
	waitTerminalExits(t, hub, events, map[string]*terminalProcess{id: entry})
}
