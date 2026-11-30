package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/Ady-JK/paladin/core/internal/snapshot"
)

type comparisonFixture struct {
	dir string
	run func(context.Context, string, string) ([]snapshot.Delta, error)
}

func (f comparisonFixture) Dir() string { return f.dir }
func (f comparisonFixture) Compare(ctx context.Context, from, to string) ([]snapshot.Delta, error) {
	return f.run(ctx, from, to)
}

func TestComparisonPrefetchBoundsWorkersAndReusesPairs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r AgentRuntime
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pairs := [][2]string{{"a", "b"}, {"c", "d"}, {"e", "f"}, {"g", "h"}, {"i", "j"}}
		gates := map[[2]string]chan struct{}{}
		for _, pair := range pairs {
			gates[pair] = make(chan struct{})
		}
		started := make(chan [2]string, 8)
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		var cachedCalls atomic.Int32
		var wrongContext atomic.Bool
		source := comparisonFixture{dir: "fixture", run: func(got context.Context, from, to string) ([]snapshot.Delta, error) {
			if got != ctx {
				wrongContext.Store(true)
			}
			if from == "cached" {
				cachedCalls.Add(1)
				return nil, nil
			}
			pair := [2]string{from, to}
			started <- pair
			select {
			case <-gates[pair]:
			case <-release:
			}
			return []snapshot.Delta{{Path: from + "->" + to}}, nil
		}}
		if _, err := r.compare(ctx, source, "cached", "answer"); err != nil {
			t.Fatal(err)
		}
		input := append([][2]string{{"same", "same"}, {"cached", "answer"}, pairs[0]}, pairs...)
		done := make(chan struct{})
		go func() { r.prefetchCompares(ctx, source, input); close(done) }()
		defer func() { unblock(); <-done }()
		synctest.Wait()
		if n := len(started); n != 4 {
			t.Fatalf("started %d comparisons before any finished, want 4", n)
		}
		first := <-started
		gate, ok := gates[first]
		if !ok {
			t.Fatalf("unexpected comparison %v", first)
		}
		select {
		case <-done:
			t.Fatal("prefetch returned while comparisons were still running")
		default:
		}
		close(gate)
		synctest.Wait()
		if n := len(started); n != 4 {
			t.Fatalf("after one finished, total started = %d, want 5", n+1)
		}
		select {
		case <-done:
			t.Fatal("prefetch did not join the remaining comparisons")
		default:
		}
		unblock()
		<-done
		counts := map[[2]string]int{first: 1}
		for len(started) > 0 {
			counts[<-started]++
		}
		for _, pair := range pairs {
			if counts[pair] != 1 {
				t.Errorf("comparison %v ran %d times, want once", pair, counts[pair])
			}
			got, err := r.compare(ctx, source, pair[0], pair[1])
			if err != nil || len(got) != 1 || got[0].Path != pair[0]+"->"+pair[1] {
				t.Fatalf("cached comparison %v: %v, %v", pair, got, err)
			}
		}
		if len(counts) != len(pairs) || len(started) != 0 || cachedCalls.Load() != 1 || wrongContext.Load() {
			t.Fatalf("comparison work changed: calls=%v, extra=%d, precached=%d, wrongContext=%v", counts, len(started), cachedCalls.Load(), wrongContext.Load())
		}
	})
}

func TestComparisonPrefetchJoinsCancelledWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r AgentRuntime
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		cancelled := make(chan struct{})
		source := comparisonFixture{dir: "fixture", run: func(got context.Context, _, _ string) ([]snapshot.Delta, error) {
			select {
			case <-got.Done():
				close(cancelled)
			case <-release:
				return nil, errors.New("comparison did not receive cancellation")
			}
			<-release
			return nil, got.Err()
		}}
		done := make(chan struct{})
		go func() { r.prefetchCompares(ctx, source, [][2]string{{"before", "after"}}); close(done) }()
		defer func() { cancel(); unblock(); <-done }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-cancelled:
		default:
			t.Error("comparison did not receive request cancellation")
		}
		select {
		case <-done:
			t.Error("prefetch returned before cancelled comparison finished")
		default:
		}
		unblock()
		<-done
		if _, ok := r.compares.lookup("fixture\x00before\x00after"); ok {
			t.Error("cancelled comparison was cached")
		}
	})
}

func TestComparisonPrefetchLeavesFailuresForDemandReads(t *testing.T) {
	var r AgentRuntime
	marker := errors.New("snapshot unavailable")
	var calls atomic.Int32
	source := comparisonFixture{dir: "fixture", run: func(context.Context, string, string) ([]snapshot.Delta, error) {
		if calls.Add(1) == 1 {
			return nil, marker
		}
		return []snapshot.Delta{{Path: "file.txt"}}, nil
	}}
	r.prefetchCompares(context.Background(), source, [][2]string{{"before", "after"}})
	if calls.Load() != 1 {
		t.Fatalf("prefetch attempts = %d, want 1", calls.Load())
	}
	got, err := r.compare(context.Background(), source, "before", "after")
	if err != nil || calls.Load() != 2 || len(got) != 1 || got[0].Path != "file.txt" {
		t.Fatalf("demand retry = %v, %v after %d calls", got, err, calls.Load())
	}
	if _, err := r.compare(context.Background(), source, "before", "after"); err != nil || calls.Load() != 2 {
		t.Fatalf("successful retry was not cached: %d calls, %v", calls.Load(), err)
	}
}
