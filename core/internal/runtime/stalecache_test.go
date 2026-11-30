package runtime

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestStaleCacheLoadsOnceForConcurrentFirstCallers(t *testing.T) {
	var c staleCache[int]
	var loads atomic.Int32
	release := make(chan struct{})
	load := func() (int, error) {
		loads.Add(1)
		<-release
		return 7, nil
	}
	var wg sync.WaitGroup
	results := make([]int, 4)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], _ = c.get(time.Minute, load)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1", loads.Load())
	}
	for _, v := range results {
		if v != 7 {
			t.Fatalf("results = %v", results)
		}
	}
}

func TestStaleCacheServesTheOldValueWhileRefreshing(t *testing.T) {
	var c staleCache[int]
	if v, _ := c.get(time.Millisecond, func() (int, error) { return 1, nil }); v != 1 {
		t.Fatalf("first = %d", v)
	}
	time.Sleep(5 * time.Millisecond) // now stale
	gate := make(chan struct{})
	done := make(chan struct{})
	start := time.Now()
	v, err := c.get(time.Millisecond, func() (int, error) {
		defer close(done)
		<-gate
		return 2, nil
	})
	if err != nil || v != 1 {
		t.Fatalf("stale read = %d, %v; want the old value at once", v, err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("a stale read waited for the refresh")
	}
	close(gate)
	<-done
	deadline := time.Now().Add(time.Second)
	for {
		if v, _ := c.get(time.Hour, func() (int, error) { return 99, nil }); v == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the refreshed value never replaced the old one")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStaleCacheDropsAValueWhenARefreshFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c staleCache[int]
		if v, err := c.get(time.Minute, func() (int, error) { return 1, nil }); err != nil || v != 1 {
			t.Fatalf("initial value = %d, %v", v, err)
		}
		time.Sleep(time.Minute)
		failure := errors.New("signed out")
		load := func() (int, error) { return 0, failure }
		if v, err := c.get(time.Minute, load); err != nil || v != 1 {
			t.Fatalf("stale value = %d, %v", v, err)
		}
		// Wait for the refresh itself, including its cache update, rather
		// than only for its loader callback to return.
		synctest.Wait()
		if _, err := c.get(time.Hour, load); !errors.Is(err, failure) {
			t.Fatalf("a failed refresh kept serving the old value: %v", err)
		}
	})
}

func TestStaleCacheExpiryCoalescesRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c staleCache[int]
		const ttl = time.Minute
		if v, err := c.get(ttl, func() (int, error) { return 1, nil }); err != nil || v != 1 {
			t.Fatalf("initial value = %d, %v", v, err)
		}
		time.Sleep(ttl - time.Nanosecond)
		var loads atomic.Int32
		load := func() (int, error) { loads.Add(1); return 99, nil }
		if v, err := c.get(ttl, load); err != nil || v != 1 || loads.Load() != 0 {
			t.Fatalf("fresh value reloaded: %d, %v; loads=%d", v, err, loads.Load())
		}
		time.Sleep(time.Nanosecond)
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		load = func() (int, error) {
			loads.Add(1)
			<-release
			return 2, nil
		}
		type result struct {
			value int
			err   error
		}
		const readers = 8
		results := make(chan result, readers)
		for range readers {
			go func() {
				v, err := c.get(ttl, load)
				results <- result{v, err}
			}()
		}
		synctest.Wait()
		if loads.Load() != 1 {
			t.Errorf("stale readers started %d refreshes, want 1", loads.Load())
		}
		for range readers {
			select {
			case got := <-results:
				if got.err != nil || got.value != 1 {
					t.Errorf("stale read = %d, %v", got.value, got.err)
				}
			default:
				t.Error("a stale reader waited for the blocked refresh")
			}
		}
		unblock()
		synctest.Wait()
		if v, err := c.get(time.Hour, func() (int, error) { return 99, nil }); err != nil || v != 2 {
			t.Fatalf("completed refresh was not published: %d, %v", v, err)
		}
	})
}

func TestStaleCacheDoesNotKeepFailures(t *testing.T) {
	var c staleCache[int]
	if _, err := c.get(time.Hour, func() (int, error) { return 0, errors.New("boom") }); err == nil {
		t.Fatal("want the error")
	}
	if v, err := c.get(time.Hour, func() (int, error) { return 5, nil }); err != nil || v != 5 {
		t.Fatalf("after a failure the next call must load again, got %d, %v", v, err)
	}
}
