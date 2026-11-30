package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestOpenSessionSyncsCoalescePerSessionAndAllowAnotherRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var syncs openSessionSyncs
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var first, second atomic.Int32
		var callers sync.WaitGroup
		for range 16 {
			callers.Add(1)
			go func() {
				defer callers.Done()
				syncs.start(context.Background(), "first", func() { first.Add(1); <-release })
			}()
		}
		syncs.start(context.Background(), "second", func() { second.Add(1); <-release })
		callers.Wait()
		synctest.Wait()
		if first.Load() != 1 || second.Load() != 1 {
			t.Fatalf("refreshes = %d, %d; want one per session", first.Load(), second.Load())
		}
		unblock()
		synctest.Wait()
		syncs.start(context.Background(), "first", func() { first.Add(1) })
		synctest.Wait()
		if first.Load() != 2 {
			t.Fatalf("refreshes after completion = %d, want 2", first.Load())
		}
	})
}

func TestOpenSessionSyncWaitsUntilTheWorkFinishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var syncs openSessionSyncs
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		syncs.start(context.Background(), "session", func() { <-release })
		done := make(chan struct{})
		start := time.Now()
		go func() {
			syncs.await("session", 20*time.Second)
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("deletion wait returned before the refresh finished")
		default:
		}
		unblock()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("deletion wait did not observe refresh completion")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("completion waited for a timeout: %v", elapsed)
		}
	})
}

func TestOpenSessionSyncWaitTimeoutLeavesTheRefreshRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var syncs openSessionSyncs
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var calls atomic.Int32
		syncs.start(context.Background(), "session", func() { calls.Add(1); <-release })
		synctest.Wait()
		start := time.Now()
		syncs.await("session", 20*time.Second)
		if elapsed := time.Since(start); elapsed != 20*time.Second {
			t.Fatalf("wait = %v, want 20s", elapsed)
		}
		syncs.start(context.Background(), "session", func() { calls.Add(1) })
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("timeout removed an in-flight refresh: %d calls", calls.Load())
		}
		unblock()
		synctest.Wait()
		start = time.Now()
		syncs.await("session", time.Hour)
		syncs.await("missing", time.Hour)
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("waiting for completed or absent work took %v", elapsed)
		}
	})
}

func TestOpenSessionSyncsBelongToTheirRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var first, second openSessionSyncs
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var firstCalls, secondCalls atomic.Int32
		first.start(context.Background(), "same-session", func() { firstCalls.Add(1); <-release })
		second.start(context.Background(), "same-session", func() { secondCalls.Add(1) })
		synctest.Wait()
		if firstCalls.Load() != 1 || secondCalls.Load() != 1 {
			t.Fatalf("separate runtimes shared a refresh: %d, %d", firstCalls.Load(), secondCalls.Load())
		}
		start := time.Now()
		second.await("same-session", time.Hour)
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("one runtime waited for another runtime's refresh: %v", elapsed)
		}
	})
}

func TestOpenSessionSyncRejectsCancelledAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var syncs openSessionSyncs
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var calls atomic.Int32
		syncs.start(ctx, "cancelled", func() { calls.Add(1) })
		synctest.Wait()
		start := time.Now()
		syncs.await("cancelled", time.Hour)
		if calls.Load() != 0 || time.Since(start) != 0 {
			t.Fatalf("cancelled refresh was run or awaited: calls=%d, elapsed=%v", calls.Load(), time.Since(start))
		}
		// Refusing one caller must not turn a fresh owner into a closed one.
		syncs.start(context.Background(), "cancelled", func() { calls.Add(1) })
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("live-context refreshes = %d, want 1", calls.Load())
		}
	})
}
