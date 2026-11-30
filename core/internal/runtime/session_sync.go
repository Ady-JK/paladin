// Linked-session refresh dispatch and background result delivery.

package runtime

import "log"

// SyncSession refreshes a linked agent's conversation. A running Paladin turn
// owns its transcript and is left to its live event stream.
func (r *AgentRuntime) SyncSession(sessionID, cwd string) (bool, error) {
	if r.hub.Running(sessionID) {
		return false, nil
	}
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return false, err
	}
	if sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessClaude {
		return r.syncClaudeSession(sessionID, cwd)
	}
	return r.syncCodexSession(sessionID, cwd, false)
}

// syncInBackground reads a linked session's external history without holding
// the caller up. A change reaches the open chat as a session/refresh event; a
// failure only means the next open (or the periodic sync) tries again.
func (r *AgentRuntime) syncInBackground(sessionID, cwd string) {
	r.openSyncs.start(r.sideCtx, sessionID, func() {
		changed, err := r.SyncSession(sessionID, cwd)
		if err != nil {
			// A disconnected Codex must not make the local history unreadable.
			log.Printf("codex: refresh session %s: %v", sessionID, err)
			return
		}
		if changed {
			r.hub.PublishSession(sessionID, "session/refresh")
		}
	})
}
