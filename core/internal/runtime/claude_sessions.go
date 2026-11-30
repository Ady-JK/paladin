package runtime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func (r *AgentRuntime) hideClaudeSession(id string) error {
	if id == "" {
		return nil
	}
	r.claudeDiscovery.hiddenMu.Lock()
	defer r.claudeDiscovery.hiddenMu.Unlock()
	path := filepath.Join(r.dataDir, "claude-hidden.json")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	hidden := map[string]bool{}
	if len(b) > 0 {
		if err = json.Unmarshal(b, &hidden); err != nil {
			return err
		}
	}
	hidden[id] = true
	b, err = json.Marshal(hidden)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b)
}
func (r *AgentRuntime) ImportClaudeSession(id, cwd string) (Session, error) {
	return r.importClaudeSession(id, cwd, false)
}

func (r *AgentRuntime) importClaudeSession(id, cwd string, automatic bool) (Session, error) {
	r.claudeDiscovery.importMu.Lock()
	defer r.claudeDiscovery.importMu.Unlock()
	if automatic {
		r.claudeDiscovery.hiddenMu.Lock()
		data, err := os.ReadFile(filepath.Join(r.dataDir, "claude-hidden.json"))
		r.claudeDiscovery.hiddenMu.Unlock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Session{}, err
		}
		hidden := map[string]bool{}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &hidden); err != nil {
				return Session{}, err
			}
		}
		if hidden[id] {
			return Session{}, errors.New("claude session link was deleted")
		}
	}
	saved, entries, err := claude.ReadSession(id)
	if err != nil {
		return Session{}, err
	}
	metas, err := r.transcripts.ListMeta("")
	if err != nil {
		return Session{}, err
	}
	for _, m := range metas {
		if m.Harness != nil && m.Harness.Name == HarnessClaude && m.Harness.ThreadID == id {
			return r.openSession(m.SessionID, m.Cwd, true)
		}
	}
	dir := saved.Cwd
	if st, e := os.Stat(dir); e != nil || !st.IsDir() {
		dir = cwd
	}
	if dir == "" {
		dir = saved.Cwd
	}
	sess, err := r.transcripts.Create(dir, HarnessClaude, saved.Model)
	if err != nil {
		return Session{}, err
	}
	sess.Meta.Harness = &transcript.Harness{Name: HarnessClaude, ThreadID: id}
	sess.Meta.Title = shortenTitle(saved.Title)
	for _, entry := range entries {
		if at, err := time.Parse(time.RFC3339Nano, entry.Str("timestamp")); err == nil {
			sess.Meta.CreatedAt = at
			break
		}
	}
	// A half-imported session would look already linked and never be
	// retried, so any failure from here removes it.
	if err = sess.SaveMeta(); err == nil {
		err = sess.ReplaceTurns(claudeTurns(entries))
	}
	if err != nil {
		_ = r.transcripts.Delete(dir, sess.Meta.SessionID)
		return Session{}, err
	}
	return harnessSessionView(sess), nil
}

// Discovery never starts inference. It follows only Claude's project transcript
// directories and creates normal sidebar links, preserving deletion tombstones.
func (r *AgentRuntime) StartClaudeDiscovery() {
	r.claudeDiscovery.lifecycleMu.Lock()
	defer r.claudeDiscovery.lifecycleMu.Unlock()
	if r.sideCtx.Err() != nil {
		return
	}
	r.claudeDiscovery.once.Do(func() {
		r.claudeDiscovery.wg.Add(1)
		go func() {
			defer r.claudeDiscovery.wg.Done()
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				r.discoverClaude()
				select {
				case <-r.sideCtx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

type claudeDiscovery struct {
	lifecycleMu sync.Mutex
	importMu    sync.Mutex
	hiddenMu    sync.Mutex
	once        sync.Once
	wg          sync.WaitGroup
}

func (r *AgentRuntime) discoverClaude() {
	if _, err := claude.FindBinary(); err != nil {
		return
	}
	saved, err := claude.ListSessions("", "")
	if err != nil {
		return
	}
	b, _ := os.ReadFile(filepath.Join(r.dataDir, "claude-hidden.json"))
	hidden := map[string]bool{}
	_ = json.Unmarshal(b, &hidden)
	metas, err := r.transcripts.ListMeta("")
	if err != nil {
		return
	}
	held := map[string]bool{}
	for _, m := range metas {
		if m.Harness != nil && m.Harness.Name == HarnessClaude {
			held[m.Harness.ThreadID] = true
		}
	}
	changed := false
	for _, s := range saved {
		if r.sideCtx.Err() != nil {
			return
		}
		if hidden[s.ID] || held[s.ID] {
			continue
		}
		if _, err := r.importClaudeSession(s.ID, s.Cwd, true); err == nil {
			changed = true
		}
	}
	if changed {
		r.hub.PublishSession("", "sessions/changed")
	}
}
