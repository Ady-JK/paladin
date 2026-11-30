package main

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDispatcherCloseWaitsForAdmittedStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(nil, methods, func(Response) {}, dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 8})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		entered, finished := make(chan struct{}), make(chan struct{})
		d.stop("session", func() { close(entered); <-release; close(finished) })
		<-entered
		closed := make(chan struct{})
		start := time.Now()
		go func() { d.close(time.Hour); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("dispatcher close returned before its admitted stop finished")
		default:
		}
		unblock()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Error("dispatcher close did not observe stop completion")
		}
		select {
		case <-finished:
		default:
			t.Error("stop callback did not finish")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("completed stop waited for the grace timeout: %v", elapsed)
		}
	})
}

func TestDispatcherStopWaitRetainsGraceLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(nil, methods, func(Response) {}, dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 8})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		finished := make(chan struct{})
		d.stop("session", func() { <-release; close(finished) })
		synctest.Wait()
		start := time.Now()
		d.close(20 * time.Second)
		if elapsed := time.Since(start); elapsed != 20*time.Second {
			t.Errorf("stop cleanup wait = %v, want the 20s grace limit", elapsed)
		}
		select {
		case <-finished:
			t.Error("grace timeout unexpectedly finished the held stop")
		default:
		}
		start = time.Now()
		d.close(time.Hour)
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("repeated close changed its immediate-return contract: %v", elapsed)
		}
		unblock()
		synctest.Wait()
	})
}

func TestDispatcherRefusesStopAfterClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(nil, methods, func(Response) {}, dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 8})
		d.close(time.Hour)
		var calls atomic.Int32
		d.stop("late", func() { calls.Add(1) })
		synctest.Wait()
		if calls.Load() != 0 {
			t.Error("closed dispatcher admitted a late stop helper")
		}
	})
}

func TestDispatcherStopAdmissionCanRaceClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(nil, methods, func(Response) {}, dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 64})
		start, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var callers sync.WaitGroup
		var started, finished atomic.Int32
		for i := range 32 {
			callers.Add(1)
			go func() {
				defer callers.Done()
				<-start
				d.stop(fmt.Sprint(i), func() { started.Add(1); <-release; finished.Add(1) })
			}()
		}
		closed := make(chan struct{})
		go func() { <-start; d.close(time.Hour); close(closed) }()
		close(start)
		callers.Wait()
		synctest.Wait()
		select {
		case <-closed:
			if started.Load() != 0 {
				t.Error("dispatcher close raced past admitted stop helpers")
			}
		default:
		}
		unblock()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Error("dispatcher did not close after its admitted stops finished")
		}
		if started.Load() != finished.Load() {
			t.Errorf("unfinished stops: started=%d finished=%d", started.Load(), finished.Load())
		}
	})
}

func TestDispatcherCloseReportsWhetherRequestsDrained(t *testing.T) {
	limits := dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 8}
	synctest.Test(t, func(t *testing.T) {
		idle := newDispatcher(nil, methods, func(Response) {}, limits)
		if !idle.close(time.Second) {
			t.Fatal("an idle dispatcher did not report a completed drain")
		}
		if !idle.close(time.Second) {
			t.Fatal("closing again must report the earlier completed drain")
		}
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		busy := newDispatcher(nil, methods, func(Response) {}, limits)
		busy.stop("session", func() { <-release })
		synctest.Wait()
		if busy.close(time.Second) {
			t.Fatal("close reported a drain while a request was still running")
		}
		if busy.close(time.Second) {
			t.Fatal("a repeated close reported a drain while the request was still running")
		}
		unblock()
		synctest.Wait()
		if !busy.close(time.Second) {
			t.Fatal("a repeated close missed that the request had finished")
		}
	})
}
