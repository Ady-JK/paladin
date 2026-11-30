// Local history projection and reconciliation for linked Claude sessions.

package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/harness/claudeadapter"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func claudeTurns(entries []claude.Raw) []transcript.Turn {
	out := []transcript.Turn{}
	p := claudeadapter.NewProjection()
	var user *transcript.Message
	flush := func() {
		p.Flush(nil)
		rows := append([]transcript.Message{}, p.Records...)
		if user != nil {
			rows = append([]transcript.Message{*user}, rows...)
		}
		if len(rows) > 0 {
			out = append(out, transcript.Turn{Messages: rows})
		}
		p = claudeadapter.NewProjection()
		user = nil
	}
	for _, raw := range entries {
		if raw.Str("type") == "user" && !raw.Bool("isMeta") && claude.UserText(raw.Obj("message")) != "" {
			flush()
			rec := transcript.UserMessage(claude.UserText(raw.Obj("message")))
			rec.HarnessTurn = raw.Str("uuid")
			user = &rec
		} else {
			p.Apply(raw)
		}
	}
	flush()
	return out
}
func (r *AgentRuntime) syncClaudeSession(id, cwd string) (bool, error) {
	sess, err := r.transcripts.Load(cwd, id)
	if err != nil {
		return false, err
	}
	h := sess.Meta.Harness
	if h == nil || h.Name != HarnessClaude || h.ThreadID == "" || sess.Meta.Revert != nil {
		return false, nil
	}
	// A running CLI still owns its transcript, even between root turns.
	r.claudeMu.Lock()
	th := r.claudeThreads[id]
	r.claudeMu.Unlock()
	if th != nil {
		select {
		case <-th.client.Done():
		default:
			return false, nil
		}
	}
	before, err := sess.HistoryTurns()
	if err != nil {
		return false, err
	}
	beforeBytes, err := json.Marshal(before)
	if err != nil {
		return false, err
	}
	beforeHash := sha256.Sum256(beforeBytes)
	_, entries, err := claude.ReadSession(h.ThreadID)
	if err != nil {
		return false, err
	}
	source := claudeTurns(entries)
	if len(source) == 0 {
		return false, nil
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return false, err
	}
	hash := sha256.Sum256(data)
	checkpoint := filepath.Join(sess.Dir, "claude-sync.json")
	changed := false
	err = r.hub.Gated(id, func() error {
		// Shutdown can cancel this refresh while it waits for persistence.
		if err := r.sideCtx.Err(); err != nil {
			return err
		}
		if r.hub.Running(id) {
			return nil
		}
		current, err := r.transcripts.Load(cwd, id)
		if err != nil {
			return err
		}
		if current.Meta.Harness == nil || current.Meta.Harness.ThreadID != h.ThreadID || current.Meta.Revert != nil {
			return nil
		}
		previous, err := os.ReadFile(checkpoint)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if string(previous) == string(hash[:]) {
			return nil
		}
		local, err := current.HistoryTurns()
		if err != nil {
			return err
		}
		localBytes, err := json.Marshal(local)
		if err != nil {
			return err
		}
		if sha256.Sum256(localBytes) != beforeHash {
			return nil
		}
		byID := map[string]transcript.Turn{}
		for _, t := range local {
			if key := harnessTurnID(t); key != "" {
				byID[key] = t
			}
		}
		for i := range source {
			if old, ok := byID[harnessTurnID(source[i])]; ok {
				source[i].Stats = old.Stats
				for j := range source[i].Messages {
					if source[i].Messages[j].Role == transcript.RoleUser && len(old.Messages) > 0 {
						source[i].Messages[j].Attachments = old.Messages[0].Attachments
						source[i].Messages[j].Display = old.Messages[0].Display
					}
				}
			}
		}
		if err := current.ReplaceTurns(source); err != nil {
			return err
		}
		changed = true
		return atomicfile.Write(checkpoint, hash[:])
	})
	return changed, err
}
