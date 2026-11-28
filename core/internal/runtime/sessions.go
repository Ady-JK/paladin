// Session lifecycle: open, list, history, todos, fork, rename, delete.

package runtime

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/syserr"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

type Session struct {
	Cwd       string `json:"cwd"`
	Model     string `json:"model"`
	Provider  string `json:"provider"`
	SessionID string `json:"sessionId"`
	// Revert is the session's pending undo, if any.
	Revert *session.RevertInfo `json:"revert,omitempty"`
	// Worktree is set for sessions working in a managed git worktree.
	Worktree *session.WorktreeInfo `json:"worktree,omitempty"`
	// Subagent is set when the session is a subagent's child session.
	Subagent *session.SubagentInfo `json:"subagent,omitempty"`
	// Harness names the external agent running the session ("codex").
	Harness string `json:"harness,omitempty"`
}

// runtimeSessions adapts the transcript store to agent.SessionSource.
type runtimeSessions struct{ r *AgentRuntime }

// SessionDir returns a session's folder on disk, or "" when it cannot be
// found. Logging uses it to find where a session's error.log lives
// without opening the session.
func (r *AgentRuntime) SessionDir(sessionID, cwd string) string {
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return ""
	}
	return sess.Dir
}

func (s runtimeSessions) LoadSession(cwd, sessionID string) (transcript.Session, error) {
	return s.r.loadSessionWithRecovery(cwd, sessionID)
}

func (r *AgentRuntime) loadSessionWithRecovery(cwd, sessionID string) (transcript.Session, error) {
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return sess, err
	}
	if _, err := sess.RecoverInterrupted(); err != nil {
		return sess, fmt.Errorf("recover interrupted turn: %w", err)
	}
	return sess, nil
}

// OpenSession opens a session for the UI. A linked chat opens from the history
// on disk at once; see openSession for what is read afterwards.
func (r *AgentRuntime) OpenSession(sessionID, cwd string) (Session, error) {
	return r.openSession(sessionID, cwd, false)
}

// openSession opens an existing session, or creates one when sessionID is empty.
// An external client may have written to a linked session since it was last
// open. Callers that need that history before they go on (an import) pass
// syncFirst; the UI does not, because a slow or disconnected CLI must not hold
// up the history that is already on disk. A change found afterwards reaches an
// open chat as a session/refresh event.
func (r *AgentRuntime) openSession(sessionID, cwd string, syncFirst bool) (Session, error) {
	if strings.TrimSpace(sessionID) != "" {
		if syncFirst {
			if _, err := r.SyncSession(sessionID, cwd); err != nil {
				// A disconnected Codex must not make the local history unreadable.
				log.Printf("codex: refresh session %s: %v", sessionID, err)
			}
		}
		sess, err := r.loadSessionWithRecovery(cwd, sessionID)
		if err != nil {
			return Session{}, err
		}
		if !syncFirst {
			r.syncInBackground(sessionID, cwd)
		}
		if sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessClaude {
			r.WarmClaude(sess.Meta.Cwd)
		}
		provider := ""
		if sess.Meta.Provider != nil {
			provider = *sess.Meta.Provider
		}
		model := ""
		if sess.Meta.Model != nil {
			model = *sess.Meta.Model
		}
		opened := Session{SessionID: sess.Meta.SessionID, Cwd: sess.Meta.Cwd, Provider: provider, Model: model,
			Revert: session.RevertView(sess.Meta.Revert), Worktree: session.WorktreeView(sess.Meta.Worktree),
			Subagent: session.SubagentView(sess.Meta.Subagent), Harness: session.HarnessName(sess.Meta.Harness)}
		if opened.Subagent != nil {
			opened.Subagent.Status = r.subagents.status(opened.SessionID, opened.Subagent.Status)
		}
		return opened, nil
	}
	if strings.TrimSpace(cwd) == "" {
		return Session{}, fmt.Errorf("cwd is required to create a session")
	}
	entry, provider, err := r.resolveProvider("", "")
	if err != nil {
		return Session{}, err
	}
	sess, err := r.transcripts.Create(cwd, entry.Name, provider.Model())
	if err != nil {
		return Session{}, err
	}
	return Session{SessionID: sess.Meta.SessionID, Cwd: sess.Meta.Cwd, Provider: entry.Name, Model: provider.Model()}, nil
}

func (r *AgentRuntime) ListSessions(cwd string, limit int) ([]session.SessionInfo, error) {
	if limit < 0 {
		limit = 0
	}
	infos, err := r.transcripts.List(cwd, limit)
	if err != nil {
		return nil, err
	}
	out := make([]session.SessionInfo, 0, len(infos))
	for _, info := range infos {
		view := session.InfoFrom(info.Meta, info.MessageCount, info.Title)
		view.Damaged = info.Damaged
		if view.Subagent != nil {
			view.Subagent.Status = r.subagents.status(view.SessionID, view.Subagent.Status)
		}
		out = append(out, view)
	}
	return out, nil
}

func (r *AgentRuntime) SessionHistory(sessionID, cwd string) ([]session.HistoryMessage, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("session id is required")
	}
	sess, err := r.loadSessionWithRecovery(cwd, sessionID)
	if err != nil {
		return nil, err
	}
	turns, err := r.historyCache.read(sess)
	if err != nil {
		return nil, err
	}
	r.checkCodexRepair(sess)
	msgs, statsAt := transcript.Flatten(turns)
	rows := session.HistoryViewStats(visibleMessages(sess.Meta, annotateHarness(sess.Meta, msgs)), statsAt)
	if err := annotateProtection(sess, rows, turns); err != nil {
		markProtectionUnknown(rows)
	}
	return rows, nil
}

// SessionHistoryPage is SessionHistory limited to one window of rows:
// the newest limit rows, or the window ending just before before.
func (r *AgentRuntime) SessionHistoryPage(sessionID, cwd string, limit, before int) (session.HistoryPage, error) {
	if strings.TrimSpace(sessionID) == "" {
		return session.HistoryPage{}, fmt.Errorf("session id is required")
	}
	sess, err := r.loadSessionWithRecovery(cwd, sessionID)
	if err != nil {
		return session.HistoryPage{}, err
	}
	visibleBefore := -1
	if sess.Meta.Revert != nil {
		visibleBefore = sess.Meta.Revert.Index
	}
	window, err := sess.HistoryWindow(limit, before, visibleBefore)
	if err != nil {
		return session.HistoryPage{}, err
	}
	r.checkCodexRepair(sess)
	msgs, statsAt := transcript.Flatten(window.Turns)
	if window.NextStats != nil {
		if statsAt == nil {
			statsAt = map[int]*transcript.TurnStats{}
		}
		statsAt[window.NextStatsAt] = window.NextStats
	}
	count := len(msgs)
	context := make([]transcript.Message, 0, count+len(window.Replies))
	context = append(context, msgs...)
	context = append(context, window.Replies...)
	msgs = annotateHarness(sess.Meta, context)[:count]
	if visibleBefore >= window.MessageOffset && visibleBefore < window.MessageOffset+len(msgs) {
		msgs = msgs[:visibleBefore-window.MessageOffset]
	}
	page := session.HistoryWindowView(msgs, statsAt, window)
	if err := annotateProtectionAt(sess, page.Messages, window.Turns, window.MessageOffset); err != nil {
		markProtectionUnknown(page.Messages)
	}
	return page, nil
}

// SessionImages reports just the image references in a transcript.
// The renderer uses it after a turn instead of re-reading (and
// re-sending) the whole history to find a screenshot.
func (r *AgentRuntime) SessionImages(sessionID, cwd string) (session.ImagesView, error) {
	if strings.TrimSpace(sessionID) == "" {
		return session.ImagesView{}, fmt.Errorf("session id is required")
	}
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return session.ImagesView{}, err
	}
	visibleBefore := -1
	if sess.Meta.Revert != nil {
		visibleBefore = sess.Meta.Revert.Index
	}
	latest, images, err := sess.ImageReferences(visibleBefore)
	if err != nil {
		return session.ImagesView{}, err
	}
	view := session.ImagesView{LatestUser: latest, Images: []session.ImageRef{}}
	for _, image := range images {
		view.Images = append(view.Images, session.ImageRef{Index: image.Index, Role: image.Role, Path: image.Path, Name: image.Name})
	}
	return view, nil
}

// SessionTodos returns the session's activity list for the UI's todo
// hat above the composer: empty when the agent has not planned yet,
// never an error for a missing file.
func (r *AgentRuntime) SessionTodos(sessionID, cwd string) ([]session.TodoEntry, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("session id is required")
	}
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(sess.Dir, session.TodoFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return []session.TodoEntry{}, nil
		}
		return nil, fmt.Errorf("io: session todos: %s", syserr.Str(err))
	}
	return session.TodosView(data), nil
}

// ClearSessionTodos drops the session's activity list. A missing file
// is a no-op so clearing before the first plan never errors.
func (r *AgentRuntime) ClearSessionTodos(sessionID, cwd string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id is required")
	}
	sess, err := r.transcripts.Load(cwd, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(sess.Dir, session.TodoFileName)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("io: session todos: %s", syserr.Str(err))
	}
	return nil
}

// dropFinishedTodos removes a fully-landed plan at the start of a new
// turn: when the user's next message arrives and every step of the
// stored list is finished or cancelled, the list is dropped so the
// panel goes empty until the agent plans the new work. Resume turns
// never drop — they continue the same work — and anything unfinished
// or unparsable stays put.
func (r *AgentRuntime) dropFinishedTodos(sess transcript.Session, resume bool) {
	if resume {
		return
	}
	data, err := os.ReadFile(filepath.Join(sess.Dir, session.TodoFileName))
	if err != nil {
		return
	}
	if !session.TodosFinished(data) {
		return
	}
	_ = os.Remove(filepath.Join(sess.Dir, session.TodoFileName))
}

func (r *AgentRuntime) DeleteSession(sessionID, cwd string) (bool, error) {
	if strings.TrimSpace(sessionID) == "" {
		return false, fmt.Errorf("session id is required")
	}
	r.awaitOpenSync(sessionID, 20*time.Second)
	sess, loadErr := r.transcripts.Load(cwd, sessionID)
	if loadErr == nil && sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessClaude {
		r.claudeDiscovery.importMu.Lock()
		defer r.claudeDiscovery.importMu.Unlock()
	}
	if loadErr != nil {
		if err := r.transcripts.CheckExists(cwd, sessionID); err != nil {
			return false, err
		}
		if r.hub.Busy(sessionID) {
			return false, fmt.Errorf("cannot stop session %q: %w", sessionID, loadErr)
		}
	}
	// Forget it first so a finishing child cannot wake it again, then
	// delete its children before stopping it.
	r.subagents.forget(sessionID)
	if loadErr == nil {
		if err := r.subagents.deleteChildren(sess); err != nil {
			return false, err
		}
	}
	// A running turn would re-create the transcript when it persists:
	// stop it (and its queue) and let it land before deleting.
	if r.hub.Busy(sessionID) {
		r.hub.StopSession(sessionID, "")
		if !r.hub.WaitIdle(sessionID, 15*time.Second) {
			return false, fmt.Errorf("session %q is still stopping; try again", sessionID)
		}
	}
	// A finished turn's done callback may still be recording its end.
	r.hub.SettleDone(5 * time.Second)
	if loadErr == nil {
		if sa := sess.Meta.Subagent; sa != nil {
			_ = r.transcripts.UpdateMeta(sess.Meta.Cwd, sa.ParentID, func(m *transcript.Meta) error {
				m.Children = slices.DeleteFunc(m.Children, func(id string) bool { return id == sessionID })
				return nil
			})
		}
	}
	if loadErr == nil && sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessCodex && sess.Meta.Harness.ThreadID != "" {
		if err := r.hideCodexThread(sess.Meta.Harness.ThreadID); err != nil {
			return false, fmt.Errorf("remember deleted Codex session: %w", err)
		}
	}
	if loadErr == nil && sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessClaude {
		r.forgetClaudeThread(sessionID)
		if err := r.hideClaudeSession(sess.Meta.Harness.ThreadID); err != nil {
			return false, err
		}
	}
	if err := r.transcripts.Delete(cwd, sessionID); err != nil {
		return false, err
	}
	return true, nil
}

// ForkSession copies a session into a new one and returns its info.
func (r *AgentRuntime) ForkSession(sessionID, cwd string) (session.SessionInfo, error) {
	// A fork mid-turn copies what is on disk: every finished turn.
	fork, err := r.transcripts.Fork(cwd, sessionID)
	if err != nil {
		return session.SessionInfo{}, err
	}
	msgs, _ := fork.History()
	count := 0
	for _, m := range msgs {
		if m.Visible() {
			count++
		}
	}
	return session.InfoFrom(fork.Meta, count, fork.Meta.Title), nil
}

// RenameSession sets (or clears) a session's title.
func (r *AgentRuntime) RenameSession(sessionID, cwd, title string) error {
	return r.transcripts.Rename(cwd, sessionID, title)
}

// syncInBackground reads a linked session's external history without holding
// the caller up. A change reaches the open chat as a session/refresh event; a
// failure only means the next open (or the periodic sync) tries again.
func (r *AgentRuntime) syncInBackground(sessionID, cwd string) {
	done := make(chan struct{})
	if _, busy := r.openSyncs.LoadOrStore(sessionID, done); busy {
		return
	}
	go func() {
		defer func() {
			r.openSyncs.Delete(sessionID)
			close(done)
		}()
		changed, err := r.SyncSession(sessionID, cwd)
		if err != nil {
			// A disconnected Codex must not make the local history unreadable.
			log.Printf("codex: refresh session %s: %v", sessionID, err)
			return
		}
		if changed {
			r.hub.PublishSession(sessionID, "session/refresh")
		}
	}()
}

// awaitOpenSync lets a background sync started by an open finish before the
// caller removes the session's files, so it cannot write into a directory that
// is being deleted. It gives up after limit: the sync is bounded by its own
// timeouts anyway.
func (r *AgentRuntime) awaitOpenSync(sessionID string, limit time.Duration) {
	v, ok := r.openSyncs.Load(sessionID)
	if !ok {
		return
	}
	select {
	case <-v.(chan struct{}):
	case <-time.After(limit):
	}
}
