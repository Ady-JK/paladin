package runtime

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ady-JK/paladin/core/internal/snapshot"
	"github.com/Ady-JK/paladin/core/internal/tools"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

const maxSessionDiff = 256 * 1024

type ChangedFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	// Added and Removed count changed lines. They are absent for a file with
	// no line counts (a binary one) or when the comparison could not be read.
	Added   *int `json:"added,omitempty"`
	Removed *int `json:"removed,omitempty"`
}

func canChangeFiles(name, args string) bool {
	switch name {
	case "read", "glob", "grep", "list", "web_fetch", "browser", "ask", "todo", "memory", "visual", "report_findings", "skill", "session_search":
		return false
	case "shell":
		return !tools.ShellReadOnly(args)
	default:
		return true
	}
}

// A replayed message is a copy a compaction re-recorded from the kept tail:
// its original is already attributed to the turn it belongs to, so it is
// skipped here. Counting it again would credit that turn's tool calls (and
// file edits) to whichever turn the copy lands in after the compaction.
func turnCanChangeFiles(msgs []transcript.Message, turns []TurnSnapshot) map[int]bool {
	out := make(map[int]bool, len(turns))
	ti := -1
	for i, msg := range msgs {
		for ti+1 < len(turns) && turns[ti+1].Turn <= i {
			ti++
		}
		if ti < 0 || msg.Replay || msg.Role != transcript.RoleAssistant || msg.ToolCalls == nil {
			continue
		}
		for _, call := range *msg.ToolCalls {
			if canChangeFiles(call.Name, call.Arguments) {
				out[turns[ti].Turn] = true
			}
		}
	}
	return out
}

type ChangeTurn struct {
	Turn    int           `json:"turn"`
	Files   []ChangedFile `json:"files"`
	CallIDs []string      `json:"callIds"`
}

type SessionChangesView struct {
	Available bool          `json:"available"`
	Turns     []ChangeTurn  `json:"turns"`
	Files     []ChangedFile `json:"files"`
}

type SessionDiffView struct {
	Path      string `json:"path"`
	Patch     string `json:"patch"`
	Truncated bool   `json:"truncated"`
}

type fileState struct{ first, last string }

func changeStatus(f fileState) string {
	if f.first == "" && f.last != "" {
		return "created"
	}
	if f.first != "" && f.last == "" {
		return "deleted"
	}
	return "modified"
}

func changedFile(d snapshot.Delta) ChangedFile {
	f := ChangedFile{Path: d.Path, Status: changeStatus(fileState{first: d.Before, last: d.After})}
	if d.Counted {
		added, removed := d.Added, d.Removed
		f.Added, f.Removed = &added, &removed
	}
	return f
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
func (r *AgentRuntime) compare(ctx context.Context, repo *snapshot.Repo, from, to string) ([]snapshot.Delta, error) {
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
func (r *AgentRuntime) prefetchCompares(ctx context.Context, repo *snapshot.Repo, pairs [][2]string) {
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

func hasPath(deltas []snapshot.Delta, path string) bool {
	for _, d := range deltas {
		if d.Path == path {
			return true
		}
	}
	return false
}

// fileSpan is a file's state across the session and the two trees that
// bracket every change to it: the start of the first turn that touched it and
// the end of the last.
type fileSpan struct {
	state    fileState
	from, to string
}

// sessionFiles lists the files whose last state differs from their first, each
// with its line counts over its span. A file touched by one turn shares that
// turn's comparison, so only a file touched by several turns costs another
// (once: later refreshes find it in the cache). Counts are an extra, so a
// comparison that cannot be read leaves them out rather than hiding the list.
func (r *AgentRuntime) sessionFiles(ctx context.Context, repo *snapshot.Repo, all map[string]fileSpan) []ChangedFile {
	paths := make([]string, 0, len(all))
	for path, span := range all {
		if span.state.first != span.state.last {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	spans := make([][2]string, len(paths))
	for i, path := range paths {
		spans[i] = [2]string{all[path].from, all[path].to}
	}
	r.prefetchCompares(ctx, repo, spans)
	files := make([]ChangedFile, 0, len(paths))
	bySpan := map[[2]string]map[string]snapshot.Delta{}
	for _, path := range paths {
		span := all[path]
		f := ChangedFile{Path: path, Status: changeStatus(span.state)}
		key := [2]string{span.from, span.to}
		index, seen := bySpan[key]
		if !seen {
			if deltas, err := r.compare(ctx, repo, span.from, span.to); err == nil {
				index = make(map[string]snapshot.Delta, len(deltas))
				for _, d := range deltas {
					index[d.Path] = d
				}
			}
			bySpan[key] = index
		}
		if d, ok := index[path]; ok && d.Counted {
			added, removed := d.Added, d.Removed
			f.Added, f.Removed = &added, &removed
		}
		files = append(files, f)
	}
	return files
}

// visibleTurns loads the session's turn snapshots, hiding the turns a
// legacy pending revert would remove, plus the messages those turns
// cover (needed to map tool calls to their turn).
func (r *AgentRuntime) visibleTurns(sessionID, cwd string) (*snapshot.Repo, []TurnSnapshot, []transcript.Message, error) {
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return nil, nil, nil, err
	}
	repo := r.snapRepo(sess.Meta.Cwd)
	if repo == nil {
		return nil, nil, nil, nil
	}
	turns, err := readTurnSnapshots(sess.Dir)
	if err != nil {
		return nil, nil, nil, err
	}
	history, err := r.historyCache.read(sess)
	if err != nil {
		return nil, nil, nil, err
	}
	msgs, _ := transcript.Flatten(history)
	msgs = visibleMessages(sess.Meta, msgs)
	if rv := sess.Meta.Revert; rv != nil {
		kept := turns[:0]
		for _, t := range turns {
			if t.Turn < rv.Index {
				kept = append(kept, t)
			}
		}
		turns = kept
	}
	return repo, turns, msgs, nil
}

// turnCallIDs groups every tool call under the turn whose user row
// starts before it, keyed by that turn's message index. The renderer
// matches a just-settled call to its turn while the turn is running.
func turnCallIDs(msgs []transcript.Message, turns []TurnSnapshot) map[int][]string {
	out := make(map[int][]string, len(turns))
	if len(turns) == 0 {
		return out
	}
	ti := -1
	for i, m := range msgs {
		for ti+1 < len(turns) && turns[ti+1].Turn <= i {
			ti++
		}
		if ti < 0 || m.Replay || m.Role != transcript.RoleAssistant || m.ToolCalls == nil {
			continue
		}
		for _, call := range *m.ToolCalls {
			if call.ID != "" {
				out[turns[ti].Turn] = append(out[turns[ti].Turn], call.ID)
			}
		}
	}
	return out
}

// liveTreeTTL bounds how long a working-folder snapshot is reused while a turn
// runs. Every change-list and per-file diff request needs the folder as it is
// now, and a snapshot walks the whole tree and writes a commit. A busy turn
// used to take one per request, so opening a diff queued behind the live
// counters' dozens of them.
const liveTreeTTL = 2 * time.Second

type liveTree struct {
	mu   sync.Mutex
	tree string
	mark int
	at   time.Time
}

// currentTree snapshots the folder for a change view. While a turn runs it
// reuses the last snapshot until a file-changing tool settles or liveTreeTTL
// passes; callers share one in-flight snapshot instead of each taking their
// own. With no turn running it always takes a fresh one.
func (r *AgentRuntime) currentTree(ctx context.Context, repo *snapshot.Repo, sessionID string) (string, error) {
	mark, running := r.hub.runningChangeMark(sessionID)
	if !running {
		return repo.Snapshot(ctx)
	}
	v, _ := r.liveTrees.LoadOrStore(repo.Dir(), &liveTree{})
	lt := v.(*liveTree)
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if lt.tree != "" && lt.mark == mark && time.Since(lt.at) < liveTreeTTL {
		return lt.tree, nil
	}
	tree, err := repo.Snapshot(ctx)
	if err != nil {
		return "", err
	}
	lt.tree, lt.mark, lt.at = tree, mark, time.Now()
	return tree, nil
}

// SessionChanges groups files by turn using completed turn snapshots.
func (r *AgentRuntime) SessionChanges(sessionID, cwd string) (SessionChangesView, error) {
	defer r.undo.lock(sessionID)()
	view := SessionChangesView{Turns: []ChangeTurn{}, Files: []ChangedFile{}}
	repo, turns, msgs, err := r.visibleTurns(sessionID, cwd)
	if err != nil || repo == nil {
		return view, err
	}
	view.Available = true
	if len(turns) == 0 {
		return view, nil
	}
	callIDs := turnCallIDs(msgs, turns)
	mutating := turnCanChangeFiles(msgs, turns)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var current string
	type step struct {
		ts TurnSnapshot
		to string
	}
	var steps []step
	for i, ts := range turns {
		// A completed turn with no tool calls cannot have edited files.
		if !mutating[ts.Turn] && !(i == len(turns)-1 && r.hub.runningCanChangeFiles(sessionID)) {
			continue
		}
		to := ts.After
		if to == "" && i+1 < len(turns) {
			to = turns[i+1].Tree
		}
		if to == "" {
			if current == "" {
				current, err = r.currentTree(ctx, repo, sessionID)
				if err != nil {
					return view, err
				}
			}
			to = current
		}
		steps = append(steps, step{ts, to})
	}
	pairs := make([][2]string, len(steps))
	for i, st := range steps {
		pairs[i] = [2]string{st.ts.Tree, st.to}
	}
	r.prefetchCompares(ctx, repo, pairs)
	all := map[string]fileSpan{}
	for _, st := range steps {
		ts, to := st.ts, st.to
		deltas, err := r.compare(ctx, repo, ts.Tree, to)
		if err != nil {
			return view, err
		}
		if len(deltas) == 0 {
			continue
		}
		files := make([]ChangedFile, 0, len(deltas))
		for _, d := range deltas {
			files = append(files, changedFile(d))
			span := fileSpan{state: fileState{first: d.Before, last: d.After}, from: ts.Tree, to: to}
			if previous, ok := all[d.Path]; ok {
				span.state.first = previous.state.first
				span.from = previous.from
			}
			all[d.Path] = span
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		view.Turns = append(view.Turns, ChangeTurn{Turn: ts.Turn, Files: files, CallIDs: callIDs[ts.Turn]})
	}
	view.Files = r.sessionFiles(ctx, repo, all)
	return view, nil
}

// SessionDiff shows the patch for one file in one turn, or across the
// retained session snapshots when turn is negative.
func (r *AgentRuntime) SessionDiff(sessionID, cwd string, turn int, path string) (SessionDiffView, error) {
	defer r.undo.lock(sessionID)()
	if err := snapshot.CheckPath(path); err != nil {
		return SessionDiffView{}, err
	}
	if turn < -1 {
		return SessionDiffView{}, fmt.Errorf("invalid turn %d", turn)
	}
	repo, turns, msgs, err := r.visibleTurns(sessionID, cwd)
	if err != nil {
		return SessionDiffView{}, err
	}
	if repo == nil || len(turns) == 0 {
		return SessionDiffView{}, fmt.Errorf("snapshots are unavailable for this session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mutating := turnCanChangeFiles(msgs, turns)
	var from, to, current string
	for i, ts := range turns {
		if !mutating[ts.Turn] && !(i == len(turns)-1 && r.hub.runningCanChangeFiles(sessionID)) {
			continue
		}
		if turn >= 0 && ts.Turn != turn {
			continue
		}
		end := ts.After
		if end == "" && i+1 < len(turns) {
			end = turns[i+1].Tree
		}
		if end == "" {
			if current == "" {
				current, err = r.currentTree(ctx, repo, sessionID)
				if err != nil {
					return SessionDiffView{}, err
				}
			}
			end = current
		}
		deltas, err := r.compare(ctx, repo, ts.Tree, end)
		if err != nil {
			return SessionDiffView{}, err
		}
		if hasPath(deltas, path) {
			if from == "" {
				from = ts.Tree
			}
			to = end
		}
	}
	if from == "" {
		return SessionDiffView{}, fmt.Errorf("file was not changed by this session in the selected scope")
	}
	deltas, err := r.compare(ctx, repo, from, to)
	if err != nil {
		return SessionDiffView{}, err
	}
	if !hasPath(deltas, path) {
		return SessionDiffView{}, fmt.Errorf("file was not changed by this session in the selected scope")
	}
	view := SessionDiffView{Path: path}
	patch, err := repo.DiffFile(ctx, from, to, path)
	if err != nil {
		return SessionDiffView{}, err
	}
	if len(patch) > maxSessionDiff {
		view.Truncated = true
		patch = patch[:maxSessionDiff]
	}
	view.Patch = strings.TrimRight(patch, "\n")
	return view, nil
}
