// Shared external-agent entry points. Agent-specific protocol and turn
// processing stay in the Codex and Claude runners.

package runtime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/harness"
	"github.com/Ady-JK/paladin/core/internal/harness/claudeadapter"
	"github.com/Ady-JK/paladin/core/internal/harness/codexadapter"
	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/transcript"
	"github.com/Ady-JK/paladin/core/internal/worktree"
)

func findHarnessBinary(name string) error {
	var err error
	switch name {
	case HarnessCodex:
		_, err = codex.FindBinary()
	case HarnessClaude:
		_, err = claude.FindBinary()
	default:
		err = fmt.Errorf("unknown harness %q", name)
	}
	return err
}

// openHarnessSession creates a session for an external agent. An empty model
// lets that agent use its default.
func (r *AgentRuntime) openHarnessSession(cwd string, opts OpenOpts) (Session, error) {
	if err := findHarnessBinary(opts.Harness); err != nil {
		return Session{}, err
	}
	model := strings.TrimSpace(opts.Model)
	create := func(dir string) (transcript.Session, error) {
		sess, err := r.transcripts.Create(dir, opts.Harness, model)
		if err != nil {
			return sess, err
		}
		sess.Meta.Harness = &transcript.Harness{Name: opts.Harness}
		return sess, nil
	}
	if !opts.Worktree {
		sess, err := create(cwd)
		if err == nil {
			err = sess.SaveMeta()
		}
		if err != nil {
			return Session{}, err
		}
		return harnessSessionView(sess), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	info, wcwd, err := r.worktrees.Create(ctx, cwd, opts.Name)
	if err != nil {
		return Session{}, err
	}
	sess, err := create(wcwd)
	if err == nil {
		sess.Meta.Worktree = toTranscriptWorktree(info, filepath.Clean(cwd))
		err = sess.SaveMeta()
	}
	if err != nil {
		_ = worktree.Remove(ctx, info, true)
		return Session{}, err
	}
	return harnessSessionView(sess), nil
}

func harnessSessionView(sess transcript.Session) Session {
	name := sess.Meta.Harness.Name
	return Session{SessionID: sess.Meta.SessionID, Cwd: sess.Meta.Cwd, Provider: name,
		Model: derefString(sess.Meta.Model), Harness: name, Worktree: session.WorktreeView(sess.Meta.Worktree)}
}

// runHarnessTurn runs a turn on the session's external agent.
func (r *AgentRuntime) runHarnessTurn(ctx context.Context, sess transcript.Session, req agent.Request, workspace string, gate func(func() error), tx chan<- agent.ChatChunk) (agent.ChatOutcome, error) {
	switch sess.Meta.Harness.Name {
	case HarnessCodex:
		return r.runCodexTurn(ctx, sess, req, workspace, gate, tx)
	case HarnessClaude:
		return r.runClaudeTurn(ctx, sess, req, workspace, gate, tx)
	}
	return agent.ChatOutcome{}, fmt.Errorf("unknown harness %q", sess.Meta.Harness.Name)
}

// Adapters have no per-session state, so selection needs no shared registry.
func adapterFor(name string) harness.Adapter {
	switch name {
	case codexadapter.Name:
		return codexadapter.New()
	case claudeadapter.Name:
		return claudeadapter.New()
	}
	return nil
}

// AnswerQuestion sends the user's answers to a question an agent asked without
// stopping its work. The adapter writes the reply in the form its agent reads; a
// turn that is running takes it in at once, and otherwise it begins a turn.
func (r *AgentRuntime) AnswerQuestion(req agent.Request, callID string, answers []harness.Answer) (TurnInfo, error) {
	if strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(callID) == "" {
		return TurnInfo{}, errors.New("session id and question id are required")
	}
	if len(answers) == 0 {
		return TurnInfo{}, errors.New("answer at least one question")
	}
	sess, err := r.transcripts.Load(req.Cwd, req.SessionID)
	if err != nil {
		return TurnInfo{}, err
	}
	if sess.Meta.Harness == nil {
		return TurnInfo{}, errors.New("this session's agent has no questions to answer")
	}
	ad := adapterFor(sess.Meta.Harness.Name)
	if ad == nil {
		return TurnInfo{}, fmt.Errorf("unknown harness %q", sess.Meta.Harness.Name)
	}
	message, display := ad.QuestionReply(callID, nil, answers)
	if r.hub.Running(req.SessionID) {
		if info, err := r.hub.Steer(req.SessionID, message, display); err == nil {
			return info, nil
		}
		// The turn ended between the check and the send: it starts a turn below.
	}
	req.Message = message
	info, _, err := r.SubmitTurn(req, SubmitOpts{Display: display})
	return info, err
}

// annotateHarness settles, for a harness session, what its stored cards could not
// know when they were written (see harness.Adapter.Annotate).
func annotateHarness(meta transcript.Meta, msgs []transcript.Message) []transcript.Message {
	if meta.Harness == nil {
		return msgs
	}
	if ad := adapterFor(meta.Harness.Name); ad != nil {
		return ad.Annotate(msgs)
	}
	return msgs
}
