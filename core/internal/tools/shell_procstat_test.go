package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/procstat"
)

func trackingContext(t *testing.T, tool *ShellTool, session string) (*ToolCtx, *recordingObserver) {
	t.Helper()
	ctx := &ToolCtx{Workspace: t.TempDir(), SessionDir: t.TempDir(), Cancel: context.Background(), SessionID: session}
	observer := &recordingObserver{}
	tool.Observe(observer)
	t.Cleanup(func() {
		observer.mu.Lock()
		started := append([]JobEvent(nil), observer.started...)
		observer.mu.Unlock()
		for _, event := range started {
			// A failed spawn may never enter the job table. The observer's
			// finish event is the completion barrier for either outcome.
			_, _ = tool.cancel(event.ID, session)
			waitFinished(t, observer, event.ID)
		}
	})
	return ctx, observer
}

func waitTracked(t *testing.T, tr *procstat.Tracker, session string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if tr.Tracked()[session] == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tracked[%s] = %d, want %d", session, tr.Tracked()[session], want)
}

func TestForegroundShellIsTrackedForItsSessionWhileRunning(t *testing.T) {
	tr := procstat.New(nil, 0)
	tool := newShellTool(tr)
	ctx, _ := trackingContext(t, tool, "fg")
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx.Cancel = cancelCtx

	done := make(chan struct{})
	var callErr error
	go func() {
		_, callErr = tool.Call(json.RawMessage(`{"cmd":"while [ ! -f release ]; do sleep 0.01; done"}`), ctx)
		close(done)
	}()
	waitCall := func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("foreground shell call did not finish")
		}
	}
	t.Cleanup(waitCall)
	waitTracked(t, tr, "fg", 1)
	if err := os.WriteFile(filepath.Join(ctx.Workspace, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitCall()
	if callErr != nil {
		t.Fatal(callErr)
	}
	if n := tr.Tracked()["fg"]; n != 0 {
		t.Fatalf("still tracked after exit: %d", n)
	}
}

func TestBackgroundShellIsTrackedUntilTheJobEnds(t *testing.T) {
	tr := procstat.New(nil, 0)
	tool := newShellTool(tr)
	ctx, observer := trackingContext(t, tool, "bg")
	id := startBackground(t, tool, ctx, `{"cmd":"while [ ! -f release ]; do sleep 0.01; done","background":true}`)
	if n := tr.Tracked()["bg"]; n != 1 {
		t.Fatalf("tracked after spawn = %d, want 1", n)
	}
	if err := os.WriteFile(filepath.Join(ctx.Workspace, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFinished(t, observer, id)
	waitTracked(t, tr, "bg", 0)
}

func TestShellToolsKeepTheirTrackersIndependent(t *testing.T) {
	first, second := procstat.New(nil, 0), procstat.New(nil, 0)
	a, b := newShellTool(first), newShellTool(second)
	const owner = "independent-shell-trackers"
	aCtx, aObserver := trackingContext(t, a, owner)
	bCtx, _ := trackingContext(t, b, owner)
	aID := startBackground(t, a, aCtx, `{"cmd":"sleep 30","background":true}`)
	startBackground(t, b, bCtx, `{"cmd":"sleep 30","background":true}`)
	if one, two := first.Tracked()[owner], second.Tracked()[owner]; one != 1 || two != 1 {
		t.Fatalf("tracked jobs = %d, %d; want one in each tracker", one, two)
	}
	if _, err := a.cancel(aID, owner); err != nil {
		t.Fatal(err)
	}
	waitFinished(t, aObserver, aID)
	if one, two := first.Tracked()[owner], second.Tracked()[owner]; one != 0 || two != 1 {
		t.Fatalf("after first job ends, tracked jobs = %d, %d; want 0, 1", one, two)
	}
	if n := procstat.Default.Tracked()[owner]; n != 0 {
		t.Fatalf("isolated jobs leaked into the shared tracker: %d", n)
	}
}

func TestDefaultShellUsesTheSharedResourceTracker(t *testing.T) {
	tool := NewShellTool()
	const owner = "default-shell-tracker"
	ctx, observer := trackingContext(t, tool, owner)
	id := startBackground(t, tool, ctx, `{"cmd":"sleep 30","background":true}`)
	if n := procstat.Default.Tracked()[owner]; n != 1 {
		t.Fatalf("default tracker has %d jobs, want 1 for resource accounting", n)
	}
	if _, err := tool.cancel(id, owner); err != nil {
		t.Fatal(err)
	}
	waitFinished(t, observer, id)
	if n := procstat.Default.Tracked()[owner]; n != 0 {
		t.Fatalf("cancelled default job is still tracked: %d", n)
	}
}
