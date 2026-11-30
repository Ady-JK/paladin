//go:build unix

package runtime

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/claude"
)

func TestClaudeAuthStatusCancellationReleasesInheritedOutput(t *testing.T) {
	dir := t.TempDir()
	ready, release := filepath.Join(dir, "ready"), filepath.Join(dir, "release")
	t.Setenv("PALADIN_TEST_AUTH_READY", ready)
	t.Setenv("PALADIN_TEST_AUTH_RELEASE", release)
	bin := filepath.Join(dir, "claude-auth")
	// The leader waits while its child keeps stdout open. Releasing the file
	// gate also lets the old implementation finish during failing-test cleanup.
	script := `#!/bin/sh
[ "$1" = auth ] && [ "$2" = status ] || exit 2
(
  : > "$PALADIN_TEST_AUTH_READY"
  n=0
  while [ ! -f "$PALADIN_TEST_AUTH_RELEASE" ] && [ "$n" -lt 400 ]; do
    sleep 0.05
    n=$((n + 1))
  done
) &
wait
`
	if err := atomicfile.Write(bin, []byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	rt, _ := testRuntime(t)
	result := make(chan claude.Status, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- rt.loadClaudeStatus(bin)
	}()
	defer func() {
		if err := atomicfile.Write(release, nil); err != nil {
			t.Error(err)
		}
		rt.ShutdownTurns(time.Second)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("auth status worker did not finish during cleanup")
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("auth subprocess did not start its stdout-holding child")
		}
		time.Sleep(10 * time.Millisecond)
	}
	rt.ShutdownTurns(time.Second)
	select {
	case st := <-result:
		if !st.Installed || st.LoggedIn || st.Error != "Claude Code is not signed in: run `claude auth login` in a terminal" {
			t.Fatalf("cancelled status changed: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Error("runtime cancellation left auth status blocked on inherited stdout")
	}
}
