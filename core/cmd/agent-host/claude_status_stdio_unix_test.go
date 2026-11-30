//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/claude"
)

func TestStdioShutdownCancelsClaudeAuthStatus(t *testing.T) {
	stdioClaudeAuthShutdown(t, false)
}

func TestStdioShutdownJoinsClaudeSessionWarmup(t *testing.T) {
	stdioClaudeAuthShutdown(t, true)
}

func stdioClaudeAuthShutdown(t *testing.T, warmup bool) {
	t.Helper()
	dir := t.TempDir()
	ready, release := filepath.Join(dir, "ready"), filepath.Join(dir, "release")
	t.Setenv("PALADIN_TEST_AUTH_READY", ready)
	t.Setenv("PALADIN_TEST_AUTH_RELEASE", release)
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dir, "missing-codex"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	bin := filepath.Join(dir, "claude-auth")
	// A child deliberately inherits the auth process's stdout/stderr. The
	// file gate and bounded loop let a failing regression clean up normally.
	script := `#!/bin/sh
[ "$1" = auth ] && [ "$2" = status ] || exit 2
(
  n=0
  while [ ! -f "$PALADIN_TEST_AUTH_RELEASE" ] && [ "$n" -lt 400 ]; do
    sleep 0.05
    n=$((n + 1))
  done
) &
printf '%s\n' "$$" > "$PALADIN_TEST_AUTH_READY"
wait
`
	if err := atomicfile.Write(bin, []byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claude.BinEnv, bin)
	h := startLiveHost(t, buildHost(t), filepath.Join(dir, "data"))
	defer func() {
		if err := atomicfile.Write(release, nil); err != nil {
			t.Error(err)
		}
	}()
	id := ""
	if warmup {
		cwd := t.TempDir()
		opened := h.call("openSession", map[string]any{"cwd": cwd, "harness": "claude"})["result"].(map[string]any)
		// Reopening starts the production background catalog warm-up; opening
		// a new linked session only creates its local metadata.
		h.call("openSession", map[string]any{"sessionId": opened["sessionId"], "cwd": cwd})
	} else {
		id = h.send("claudeStatus", map[string]any{"deep": true})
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
			t.Fatal("auth subprocess did not start its stdout-holding child")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("auth process exited before cancellation: %v", err)
	}
	if err := h.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("host shutdown did not release the outstanding auth status request")
	}
	if status := h.cmd.ProcessState; status == nil || !status.Success() {
		t.Fatalf("host exited unsuccessfully: %v", status)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("auth process was not reaped before host exit: %v", err)
	}
	if warmup {
		return
	}
	response := h.waitLine("cancelled auth status response", func(line map[string]any) bool { return line["id"] == id })
	st, ok := response["result"].(map[string]any)
	if response["ok"] != true || !ok || st["installed"] != true || st["loggedIn"] != false ||
		st["error"] != "Claude Code is not signed in: run `claude auth login` in a terminal" {
		t.Fatalf("cancelled auth response changed: %v", response)
	}
}
