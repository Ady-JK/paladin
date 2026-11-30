// Immutable-tree comparison caching and request-owned prefetch workers.
package runtime

import (
	"context"
	"sync"

	"github.com/Ady-JK/paladin/core/internal/snapshot"
)

type treeComparisonSource interface {
	Dir() string
	Compare(context.Context, string, string) ([]snapshot.Delta, error)
}

// compareCacheSize bounds how many tree comparisons are remembered; the whole
// cache is dropped when it fills, which is rare and cheap to rebuild.
const compareCacheSize = 512

// compareCache remembers what changed between two trees. A tree id names
// fixed content, so a comparison never goes stale: it is asked for again on
// every refresh of the change list, for every open diff, and each answer used
// to cost three git launches per turn.
type compareCache struct {
	mu sync.Mutex
	m  map[string][]snapshot.Delta
}

func (c *compareCache) lookup(key string) ([]snapshot.Delta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.m[key]
	return d, ok
}

func (c *compareCache) store(key string, d []snapshot.Delta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= compareCacheSize {
		c.m = make(map[string][]snapshot.Delta)
	}
	c.m[key] = d
}

// compare is Repo.Compare through the cache. The returned slice is shared:
// callers must not change it.
func (r *AgentRuntime) compare(ctx context.Context, repo treeComparisonSource, from, to string) ([]snapshot.Delta, error) {
	key := repo.Dir() + "\x00" + from + "\x00" + to
	if d, ok := r.compares.lookup(key); ok {
		return d, nil
	}
	d, err := repo.Compare(ctx, from, to)
	if err != nil {
		return nil, err
	}
	r.compares.store(key, d)
	return d, nil
}

// compareWorkers is how many git comparisons run at once when a cold change
// list needs many of them.
const compareWorkers = 4

// prefetchCompares fills the cache for many tree pairs at a few git processes
// at a time, instead of one after another. A pair that fails is left for
// compare to report when it is asked for that pair.
func (r *AgentRuntime) prefetchCompares(ctx context.Context, repo treeComparisonSource, pairs [][2]string) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, compareWorkers)
	seen := map[[2]string]bool{}
	for _, pair := range pairs {
		if seen[pair] || pair[0] == pair[1] {
			continue
		}
		seen[pair] = true
		if _, ok := r.compares.lookup(repo.Dir() + "\x00" + pair[0] + "\x00" + pair[1]); ok {
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			_, _ = r.compare(ctx, repo, pair[0], pair[1])
		}()
	}
	wg.Wait()
}
