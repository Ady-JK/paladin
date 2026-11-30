//go:build unix

package main

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func terminalFixture(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "terminal-shell")
	if err := atomicfile.Write(path, []byte("#!/bin/sh\n"+script)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	// The script ignores the terminal's -il arguments and reads no user profile.
	t.Setenv("SHELL", path)
	return dir
}

func startFixtureTerminal(t *testing.T, hub *terminalHub, dir, session string) (string, *terminalProcess) {
	t.Helper()
	id, err := hub.start(session, dir, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := hub.owned(session, id)
	if err != nil {
		t.Fatal(err)
	}
	return id, entry
}

func waitTerminalPIDGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("terminal process %d remains after exit: %v", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitTerminalExits(t *testing.T, hub *terminalHub, events <-chan terminalEvent, entries map[string]*terminalProcess) {
	t.Helper()
	seen := make(map[string]bool)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for len(seen) < len(entries) {
		select {
		case event := <-events:
			if event.Event != "terminal/exit" {
				continue
			}
			entry := entries[event.TerminalID]
			if entry == nil || seen[event.TerminalID] || event.ExitCode == nil {
				t.Fatalf("unexpected terminal exit: %+v", event)
			}
			seen[event.TerminalID] = true
			if entry.cmd.ProcessState == nil {
				t.Fatal("exit was reported before the process was waited on")
			}
			if _, err := hub.owned(entry.sessionID, event.TerminalID); err == nil {
				t.Fatal("exited terminal remains in the hub")
			}
			waitTerminalPIDGone(t, entry.cmd.Process.Pid)
		case <-timer.C:
			t.Fatalf("terminal exit events = %d, want %d", len(seen), len(entries))
		}
	}
}

func TestTerminalCloseReapsShellAndKillsItsChild(t *testing.T) {
	// The child ignores PTY hangup so only closing the master is insufficient.
	dir := terminalFixture(t, "trap '' HUP\nsleep 60 &\nprintf 'child:%s\\n' \"$!\"\nwait\n")
	events := make(chan terminalEvent, 16)
	hub := newTerminalHub(func(event terminalEvent) { events <- event })
	t.Cleanup(hub.closeAll)
	id, entry := startFixtureTerminal(t, hub, dir, "session")
	var output strings.Builder
	var child int
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for child == 0 {
		select {
		case event := <-events:
			if event.Event != "terminal/data" || event.TerminalID != id {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(event.Data)
			if err != nil {
				t.Fatal(err)
			}
			output.Write(data)
			line, _, complete := strings.Cut(output.String(), "\n")
			if !complete {
				continue
			}
			child, err = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "child:")))
			if err != nil || child <= 0 {
				t.Fatalf("invalid terminal child output: %q", line)
			}
		case <-timer.C:
			t.Fatal("terminal child did not start")
		}
	}
	t.Cleanup(func() {
		// Independently clean up the fixture if group termination regresses.
		if group, err := syscall.Getpgid(child); err == nil && group == entry.cmd.Process.Pid {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	})
	if err := hub.close("session", id); err != nil {
		t.Fatal(err)
	}
	waitTerminalExits(t, hub, events, map[string]*terminalProcess{id: entry})
	waitTerminalPIDGone(t, child)
}

func TestTerminalCloseAllReapsEveryShell(t *testing.T) {
	dir := terminalFixture(t, "exec sleep 60\n")
	events := make(chan terminalEvent, 16)
	hub := newTerminalHub(func(event terminalEvent) { events <- event })
	t.Cleanup(hub.closeAll)
	entries := make(map[string]*terminalProcess)
	for _, session := range []string{"first", "second"} {
		id, entry := startFixtureTerminal(t, hub, dir, session)
		entries[id] = entry
	}
	hub.closeAll()
	waitTerminalExits(t, hub, events, entries)
}

func TestTerminalCloseAllReturnsWhileOutputIsBlocked(t *testing.T) {
	dir := terminalFixture(t, "printf 'ready\\n'\nexec sleep 60\n")
	events := make(chan terminalEvent, 16)
	blocked := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var first sync.Once
	hub := newTerminalHub(func(event terminalEvent) {
		if event.Event == "terminal/data" {
			first.Do(func() { close(blocked); <-release })
		}
		events <- event
	})
	t.Cleanup(hub.closeAll)
	id, entry := startFixtureTerminal(t, hub, dir, "session")
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not reach the blocked output callback")
	}
	closed := make(chan struct{})
	go func() { hub.closeAll(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal close-all waited for a blocked output callback")
	}
	unblock()
	waitTerminalExits(t, hub, events, map[string]*terminalProcess{id: entry})
}

func TestStdioTerminalOwnerClosesAtHostShutdown(t *testing.T) {
	bin := buildHost(t)
	for _, stop := range []string{"EOF", "SIGTERM"} {
		t.Run(stop, func(t *testing.T) {
			dir := terminalFixture(t, "trap '' HUP\nprintf '%s\\n' \"$$\" > \"$PALADIN_TEST_TERMINAL_READY\"\nwhile :; do sleep 1; done\n")
			ready := filepath.Join(dir, "ready")
			t.Setenv("PALADIN_TEST_TERMINAL_READY", ready)
			t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dir, "missing-codex"))
			t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dir, "missing-claude"))
			host := startLiveHost(t, bin, t.TempDir())
			response := host.call("terminalStart", map[string]any{"sessionId": "fixture", "cwd": dir, "cols": 80, "rows": 24})
			if id, ok := response["result"].(string); !ok || id == "" {
				t.Fatalf("terminal start response changed: %v", response)
			}
			deadline := time.Now().Add(5 * time.Second)
			var pid int
			for {
				data, err := os.ReadFile(ready)
				if err == nil && strings.HasSuffix(string(data), "\n") {
					pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
					if err == nil && pid > 0 {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("terminal fixture did not publish its PID")
				}
				time.Sleep(10 * time.Millisecond)
			}
			// The fixture ignores PTY hangup, so host pipe closure alone
			// cannot satisfy this test. Always retire its owned group.
			t.Cleanup(func() {
				if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
					t.Error(err)
				}
			})
			if err := syscall.Kill(pid, 0); err != nil {
				t.Fatalf("terminal exited before host shutdown: %v", err)
			}
			if stop == "EOF" {
				if err := host.stdin.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err := host.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-host.exited:
			case <-time.After(10 * time.Second):
				t.Fatal("host did not finish terminal-owner shutdown")
			}
			if state := host.cmd.ProcessState; state == nil || !state.Success() {
				t.Fatalf("host exited unsuccessfully: %v", state)
			}
			waitTerminalPIDGone(t, pid)
		})
	}
}
