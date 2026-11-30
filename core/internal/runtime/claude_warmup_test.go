package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/config"
)

func TestClaudeWarmupsCloseWaitsAndRefusesLateWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var warmups claudeWarmups
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		finished := make(chan struct{})
		warmups.start(ctx, func() { <-ctx.Done(); <-release; close(finished) })
		closed := make(chan struct{}, 3)
		cancel()
		for range 3 {
			go func() { warmups.close(); closed <- struct{}{} }()
		}
		synctest.Wait()
		if len(closed) != 0 {
			t.Errorf("%d close callers returned before warm-up cleanup finished", len(closed))
		}
		var late atomic.Int32
		warmups.start(context.Background(), func() { late.Add(1) })
		synctest.Wait()
		if late.Load() != 0 {
			t.Error("closed owner admitted a late warm-up")
		}
		unblock()
		synctest.Wait()
		if len(closed) != 3 {
			t.Errorf("close callers did not all observe completion: %d", len(closed))
		}
		select {
		case <-finished:
		default:
			t.Error("close completed without worker completion")
		}
	})
}

func TestClaudeWarmupsRejectCancelledAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var warmups claudeWarmups
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var calls atomic.Int32
		warmups.start(ctx, func() { calls.Add(1) })
		warmups.close()
		synctest.Wait()
		if calls.Load() != 0 {
			t.Fatal("cancelled owner admitted new work")
		}
	})
}

func TestClaudeWarmupsBelongToTheirRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var first, second claudeWarmups
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		first.start(context.Background(), func() { <-release })
		second.close()
		var calls atomic.Int32
		first.start(context.Background(), func() { calls.Add(1) })
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("closing another runtime disabled this warm-up owner")
		}
		unblock()
		first.close()
	})
}

func TestClaudeWarmupsStartCanRaceClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var warmups claudeWarmups
		start, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var started, finished atomic.Int32
		var callers sync.WaitGroup
		for range 32 {
			callers.Add(1)
			go func() {
				defer callers.Done()
				<-start
				warmups.start(context.Background(), func() { started.Add(1); <-release; finished.Add(1) })
			}()
		}
		closed := make(chan struct{})
		go func() { <-start; warmups.close(); close(closed) }()
		close(start)
		callers.Wait()
		synctest.Wait()
		select {
		case <-closed:
			if started.Load() != 0 {
				t.Error("close raced past admitted warm-ups")
			}
		default:
		}
		unblock()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Error("close did not finish after its admitted work")
		}
		if started.Load() != finished.Load() {
			t.Fatalf("unfinished warm-ups: started=%d finished=%d", started.Load(), finished.Load())
		}
	})
}

func TestShutdownTurnsJoinsClaudeWarmupsAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		rt := WithKeyStore(dir, config.NewConfig(dir), config.NewMemoryKeyStore())
		runs := newFakeRuns()
		rt.hub = NewHub(runs.run, func() int { return 1 })
		_, turnDone := submit(t, rt.hub, "warm-up-shutdown", "active turn")
		synctest.Wait()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer func() {
			unblock()
			rt.ShutdownTurns(time.Second)
			// ShutdownTurns leaves the index open. This isolated bubble also
			// closes that handle to release its database/sql worker.
			if rt.sessionIndex != nil {
				if err := rt.sessionIndex.Close(); err != nil {
					t.Error(err)
				}
			}
			synctest.Wait()
		}()
		cancelled := make(chan struct{})
		rt.claudeCatalog.warmups.start(rt.sideCtx, func() {
			<-rt.sideCtx.Done()
			close(cancelled)
			<-release
		})
		closed := make(chan struct{})
		go func() { rt.ShutdownTurns(time.Second); close(closed) }()
		synctest.Wait()
		select {
		case <-cancelled:
		default:
			t.Error("shutdown did not cancel its warm-up context")
		}
		select {
		case <-closed:
			t.Error("shutdown returned before cancelled warm-up cleanup finished")
		default:
		}
		select {
		case turn := <-turnDone:
			if !turn.Stopped {
				t.Errorf("active turn was not stopped: %+v", turn)
			}
		default:
			t.Error("joining a warm-up delayed cancellation of the active turn")
		}
		unblock()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Error("shutdown did not observe warm-up completion")
		}
	})
}

func TestShutdownTurnsJoinsClaudeCatalogRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		rt := WithKeyStore(dir, config.NewConfig(dir), config.NewMemoryKeyStore())
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer func() {
			unblock()
			rt.ShutdownTurns(time.Second)
			if rt.sessionIndex != nil {
				if err := rt.sessionIndex.Close(); err != nil {
					t.Error(err)
				}
			}
			synctest.Wait()
		}()
		cache := &rt.claudeCatalog.status
		if _, err := cache.get(time.Minute, func() (claude.Status, error) { return claude.Status{Version: "1"}, nil }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		var refreshed atomic.Bool
		if st, err := cache.get(time.Minute, func() (claude.Status, error) {
			<-release
			refreshed.Store(true)
			return claude.Status{Version: "2"}, nil
		}); err != nil || st.Version != "1" {
			t.Fatalf("stale read = %+v, %v; want the old value at once", st, err)
		}
		synctest.Wait()
		closed := make(chan struct{})
		go func() { rt.ShutdownTurns(time.Second); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("shutdown returned while a catalog refresh was still running")
		default:
		}
		unblock()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Error("shutdown did not observe the catalog refresh finishing")
		}
		if !refreshed.Load() {
			t.Error("the admitted refresh did not run to completion")
		}
	})
}

func TestClaudeCatalogRefusesRefreshesAfterShutdownAndKeepsServing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		rt := WithKeyStore(dir, config.NewConfig(dir), config.NewMemoryKeyStore())
		defer func() {
			if rt.sessionIndex != nil {
				if err := rt.sessionIndex.Close(); err != nil {
					t.Error(err)
				}
			}
		}()
		cache := &rt.claudeCatalog.status
		if _, err := cache.get(time.Minute, func() (claude.Status, error) { return claude.Status{Version: "1"}, nil }); err != nil {
			t.Fatal(err)
		}
		rt.ShutdownTurns(time.Second)
		time.Sleep(time.Minute)
		var loads atomic.Int32
		for range 2 {
			st, err := cache.get(time.Minute, func() (claude.Status, error) {
				loads.Add(1)
				return claude.Status{Version: "2"}, nil
			})
			if err != nil || st.Version != "1" {
				t.Fatalf("read after shutdown = %+v, %v; want the cached value", st, err)
			}
		}
		synctest.Wait()
		if loads.Load() != 0 {
			t.Fatalf("a refresh started after shutdown: %d loads", loads.Load())
		}
	})
}

// A signal can arrive while the EOF path is already shutting the runtime down,
// so ShutdownTurns must tolerate being entered from several goroutines.
func TestConcurrentShutdownTurnsAllReturnAndStopTheTurnOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		rt := WithKeyStore(dir, config.NewConfig(dir), config.NewMemoryKeyStore())
		defer func() {
			if err := rt.ReleaseSessionIndex(); err != nil {
				t.Error(err)
			}
		}()
		runs := newFakeRuns()
		rt.hub = NewHub(runs.run, func() int { return 1 })
		_, turnDone := submit(t, rt.hub, "concurrent-shutdown", "active turn")
		synctest.Wait()

		const callers = 3
		returned := make(chan struct{}, callers)
		for range callers {
			go func() { rt.ShutdownTurns(time.Second); returned <- struct{}{} }()
		}
		synctest.Wait()
		if got := len(returned); got != callers {
			t.Fatalf("%d of %d concurrent ShutdownTurns calls returned", got, callers)
		}
		select {
		case turn := <-turnDone:
			if !turn.Stopped {
				t.Errorf("turn was not stopped: %+v", turn)
			}
		default:
			t.Error("the active turn never finished")
		}
		select {
		case extra := <-turnDone:
			t.Errorf("turn finished more than once: %+v", extra)
		default:
		}
	})
}
