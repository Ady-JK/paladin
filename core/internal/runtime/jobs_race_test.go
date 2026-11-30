package runtime

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/tools"
)

// blocking must read the live map under the book's lock: jobs start and
// finish on other goroutines while a revert preview runs.
func TestBlockingReadsLiveJobsUnderLock(t *testing.T) {
	b := newJobBook(nil)
	dir := t.TempDir()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			id := "j" + strconv.Itoa(i)
			b.mu.Lock()
			b.live[id] = &JobRecord{ID: id, SessionID: "s", Command: "sleep"}
			b.mu.Unlock()
			b.mu.Lock()
			delete(b.live, id)
			b.mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			_ = b.blocking("s", dir)
		}
	}()
	wg.Wait()
}

func TestForegroundJobHandoffAndCompletionLeaveNoLiveMonitor(t *testing.T) {
	dir := t.TempDir()
	rt, _ := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	b := rt.jobs
	zero := 0
	for i := range 32 {
		event := tools.JobEvent{
			ID: "handoff-" + strconv.Itoa(i), SessionDir: dir, Workspace: dir,
			StartedAt: time.Now().UTC(), Candidate: true,
		}
		// An empty owner avoids a model wake; persistence and monitor ownership
		// still follow the same foreground-to-background observer path.
		b.JobStarted(event)
		start := make(chan struct{})
		var callbacks sync.WaitGroup
		callbacks.Add(2)
		go func() {
			defer callbacks.Done()
			<-start
			b.JobBackgrounded(event)
		}()
		go func() {
			defer callbacks.Done()
			<-start
			finished := event
			finished.Status, finished.ExitCode, finished.EndedAt = tools.JobDone, &zero, time.Now().UTC()
			b.JobFinished(finished)
		}()
		close(start)
		callbacks.Wait()
	}
	for _, record := range readJobRecords(dir) {
		if !record.Finalized || record.Status != tools.JobDone {
			t.Fatalf("completed handoff left an unfinished record: %+v", record)
		}
	}
	drained := make(chan struct{})
	go func() { b.monitors.Wait(); close(drained) }()
	t.Cleanup(func() {
		b.quiesceMonitors()
		select {
		case <-drained:
		case <-time.After(5 * time.Second):
			t.Error("monitor join did not finish after cleanup")
		}
	})
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("a completed foreground handoff left a live monitor")
	}
}
