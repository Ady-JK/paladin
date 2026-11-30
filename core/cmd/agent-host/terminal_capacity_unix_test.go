//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
)

// Stand-ins exercise full limits without launching dozens of fixture shells.
func occupyTerminalSlots(hub *terminalHub, count int, sameSession bool) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for i := range count {
		owner := "session"
		if !sameSession {
			owner = fmt.Sprintf("occupied-%d", i/maxTerminalsPerSession)
		}
		hub.entries[fmt.Sprintf("stand-in-%d", i)] = &terminalProcess{sessionID: owner}
	}
}

func TestTerminalPendingStartCountsTowardLimits(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		occupied      int
		sameSession   bool
	}{
		{"global", "too many open terminals", 31, false},
		{"session", "too many open terminals for this session", 7, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := newTerminalHub(func(terminalEvent) {})
			occupyTerminalSlots(hub, tc.occupied, tc.sameSession)
			dir := t.TempDir()
			launching, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			spawnErr := errors.New("fixture PTY launch failed")
			var launches atomic.Int32
			hub.startPTY = func(*exec.Cmd, *pty.Winsize) (*os.File, error) {
				if launches.Add(1) == 1 {
					close(launching)
					<-release
				}
				return nil, spawnErr
			}
			var workers sync.WaitGroup
			t.Cleanup(func() { unblock(); workers.Wait() })
			first := make(chan error, 1)
			workers.Add(1)
			go func() {
				defer workers.Done()
				_, err := hub.start("session", dir, 80, 24)
				first <- err
			}()
			select {
			case <-launching:
			case <-time.After(5 * time.Second):
				t.Fatal("first start did not reach the held PTY launch")
			}
			second := make(chan error, 1)
			nextSession := "session"
			if !tc.sameSession {
				nextSession = "other-session"
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				_, err := hub.start(nextSession, dir, 80, 24)
				second <- err
			}()
			select {
			case err := <-second:
				if err == nil || err.Error() != tc.message {
					t.Fatalf("concurrent admission = %v, want %q before spawning", err, tc.message)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("capacity check waited on another PTY launch")
			}
			if tc.sameSession {
				if _, err := hub.start("other-session", dir, 80, 24); !errors.Is(err, spawnErr) {
					t.Fatalf("another session lost its capacity: %v", err)
				}
			}
			unblock()
			if err := <-first; !errors.Is(err, spawnErr) {
				t.Fatalf("first launch error changed: %v", err)
			}
			if _, err := hub.start("session", dir, 80, 24); !errors.Is(err, spawnErr) {
				t.Fatalf("failed launch retained its slot: %v", err)
			}
		})
	}
}

func TestTerminalPublishedStartDoesNotKeepAnExtraSlot(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		occupied      int
		sameSession   bool
	}{
		{"global", "too many open terminals", 30, false},
		{"session", "too many open terminals for this session", 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := terminalFixture(t, "exec sleep 60\n")
			events := make(chan terminalEvent, 16)
			hub := newTerminalHub(func(event terminalEvent) { events <- event })
			occupyTerminalSlots(hub, tc.occupied, tc.sameSession)
			entries := make(map[string]*terminalProcess)
			t.Cleanup(func() {
				hub.mu.Lock()
				for id, entry := range hub.entries {
					if entry.cmd == nil {
						delete(hub.entries, id)
					}
				}
				hub.mu.Unlock()
				hub.closeAll()
				waitTerminalExits(t, hub, events, entries)
			})
			for range 2 {
				id, entry := startFixtureTerminal(t, hub, dir, "session")
				entries[id] = entry
			}
			if _, err := hub.start("session", dir, 80, 24); err == nil || err.Error() != tc.message {
				t.Fatalf("full capacity = %v, want %q", err, tc.message)
			}
		})
	}
}
