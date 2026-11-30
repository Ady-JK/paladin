package runtime

import (
	"context"
	"strings"

	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/harness/codexadapter"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

// checkCodexRepair looks over a Codex session the first time this process shows
// it, in the background, for commands whose outcome its transcript never got.
func (r *AgentRuntime) checkCodexRepair(sess transcript.Session) {
	h := sess.Meta.Harness
	if h == nil || h.Name != HarnessCodex || h.ThreadID == "" {
		return
	}
	if _, seen := r.codexRepaired.LoadOrStore(sess.Meta.SessionID, true); seen {
		return
	}
	go r.repairCodexSession(sess.Meta.Cwd, sess.Meta.SessionID, h.ThreadID)
}

// repairCodexSession settles shell cards that never learned how their command ended:
// ones left running when their turn ended, and ones an older Paladin closed as unknown
// or interrupted. Codex keeps the real record, so the card gets the real outcome.
// A running command that Codex cannot vouch for, and that no live thread follows
// any more, reads unknown: Paladin lost track of it, and "running" would be a claim.
func (r *AgentRuntime) repairCodexSession(cwd, sessionID, threadID string) {
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return
	}
	msgs, err := sess.RepairCandidates()
	if err != nil {
		return
	}
	candidates := map[string]string{} // call id -> stored result
	for _, m := range msgs {
		if m.Role == transcript.RoleTool && m.Name != nil && *m.Name == "shell" && m.ToolCallID != nil && codexadapter.Unresolved(m.Content) {
			candidates[*m.ToolCallID] = m.Content
		}
	}
	r.codexMu.Lock()
	live := r.codexThreads[sessionID]
	r.codexMu.Unlock()
	if live != nil {
		live.bg.mu.Lock()
		for id := range live.bg.cmds {
			delete(candidates, id) // it will settle itself
		}
		live.bg.mu.Unlock()
	}
	if len(candidates) == 0 {
		return
	}
	// A repair outlives the history request that scheduled it, but not the runtime.
	ctx, cancel := context.WithTimeout(r.sideCtx, codexStartTimeout)
	defer cancel()
	client, err := r.codex.Client(ctx)
	if err != nil {
		return
	}
	turns, err := client.ThreadTurns(ctx, threadID)
	if err != nil {
		return
	}
	items := map[string]codex.Raw{}
	for _, turn := range turns {
		for _, it := range turn.List("items") {
			if it.Str("type") == "commandExecution" {
				items[it.Str("id")] = it
			}
		}
	}
	changed := 0
	for id, stored := range candidates {
		var result string
		var failed bool
		if it, ok := items[id]; ok && codexadapter.Settled(it) {
			result, failed = codexadapter.Outcome(it, "")
		} else if strings.Contains(stored, `"running"`) {
			result = codexadapter.UnknownResult(stored)
		} else {
			continue
		}
		if n, err := r.patchToolRow(sessionID, cwd, id, result, failed); err == nil {
			changed += n
		}
	}
	if changed > 0 {
		r.hub.PublishSession(sessionID, "session/refresh")
	}
}
