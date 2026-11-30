package codex

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// ThreadParams are the settings a thread starts or resumes with.
type ThreadParams struct {
	Cwd            string
	Model          string
	ApprovalPolicy string // untrusted, on-request, never
	Sandbox        string // read-only, workspace-write, danger-full-access
}

func (p ThreadParams) wire() map[string]any {
	out := map[string]any{"cwd": p.Cwd, "approvalPolicy": p.ApprovalPolicy, "sandbox": p.Sandbox}
	if p.Model != "" {
		out["model"] = p.Model
	}
	return out
}

// StartThread creates a Codex thread and returns its id.
func (c *Client) StartThread(ctx context.Context, p ThreadParams) (string, error) {
	params := p.wire()
	params["serviceName"] = "paladin"
	var res struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if err := c.Call(ctx, "thread/start", params, &res); err != nil {
		return "", err
	}
	if res.Thread.ID == "" {
		return "", fmt.Errorf("codex thread/start returned no thread id")
	}
	c.noteModel(res.Thread.ID, res.Model)
	c.MarkLoaded(res.Thread.ID)
	return res.Thread.ID, nil
}

// ResumeThread loads a thread started by an earlier process.
func (c *Client) ResumeThread(ctx context.Context, threadID string, p ThreadParams) error {
	if c.Loaded(threadID) {
		return nil
	}
	params := p.wire()
	params["threadId"] = threadID
	params["excludeTurns"] = true
	var res struct {
		Model string `json:"model"`
	}
	if err := c.Call(ctx, "thread/resume", params, &res); err != nil {
		if strings.Contains(err.Error(), "already has an active writer") {
			return fmt.Errorf("this Codex thread is open in another Codex window or terminal: close it there, then send your message again")
		}
		return fmt.Errorf("resume codex thread %s: %w", threadID, err)
	}
	c.noteModel(threadID, res.Model)
	c.MarkLoaded(threadID)
	return nil
}

// TurnParams describe one turn.
type TurnParams struct {
	ThreadID       string
	Input          []map[string]any
	Cwd            string
	Model          string
	Effort         string
	ApprovalPolicy string
	SandboxPolicy  map[string]any
	// Collaboration is Codex's mode for the turn ("default" or "plan") and
	// the settings it runs with; every turn sends it so leaving plan mode sticks.
	Collaboration map[string]any
	// Summary is how Codex summarizes its reasoning ("auto", "concise",
	// "detailed" or "none"); without one it streams no reasoning at all.
	Summary string
	// ServiceTier is the speed tier for this and later turns ("priority" is
	// Codex's fast mode); empty keeps the thread's.
	ServiceTier string
}

// ReasoningSummary is the summary style to ask for: the one the user set in
// Codex's config, else "auto". A turn's own setting overrides the config, and
// some providers refuse "detailed", so the configured value is passed on.
func (c *Client) ReasoningSummary(ctx context.Context, cwd string) string {
	var res struct {
		Config Raw `json:"config"`
	}
	if err := c.Call(ctx, "config/read", map[string]any{"cwd": cwd, "includeLayers": false}, &res); err == nil {
		if style := res.Config.Str("model_reasoning_summary"); style != "" {
			return style
		}
	}
	return "auto"
}

// StartTurn begins a turn and returns its id.
func (c *Client) StartTurn(ctx context.Context, p TurnParams) (string, error) {
	params := map[string]any{"threadId": p.ThreadID, "input": p.Input}
	if p.Cwd != "" {
		params["cwd"] = p.Cwd
	}
	if p.Model != "" {
		params["model"] = p.Model
	}
	if p.Effort != "" {
		params["effort"] = p.Effort
	}
	if p.ApprovalPolicy != "" {
		params["approvalPolicy"] = p.ApprovalPolicy
	}
	if p.SandboxPolicy != nil {
		params["sandboxPolicy"] = p.SandboxPolicy
	}
	if p.Collaboration != nil {
		params["collaborationMode"] = p.Collaboration
	}
	if p.Summary != "" {
		params["summary"] = p.Summary
	}
	if p.ServiceTier != "" {
		params["serviceTier"] = p.ServiceTier
	}
	var res struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := c.Call(ctx, "turn/start", params, &res); err != nil {
		return "", err
	}
	return res.Turn.ID, nil
}

// SteerTurn adds a user message to the running turn.
func (c *Client) SteerTurn(ctx context.Context, threadID, turnID string, input []map[string]any) error {
	return c.Call(ctx, "turn/steer", map[string]any{"threadId": threadID, "expectedTurnId": turnID, "input": input}, nil)
}

// TerminateProcess stops a command Codex started in a thread, by the process id
// its command item carries. A thread that is already gone has nothing left to stop.
func (c *Client) TerminateProcess(ctx context.Context, threadID, processID string) error {
	err := c.Call(ctx, "thread/backgroundTerminals/terminate", map[string]any{"threadId": threadID, "processId": processID}, nil)
	if err != nil && strings.Contains(err.Error(), "thread not found") {
		return nil
	}
	return err
}

// InterruptTurn asks Codex to stop the running turn.
func (c *Client) InterruptTurn(ctx context.Context, threadID, turnID string) error {
	return c.Call(ctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, nil)
}

// RollbackThread drops the last n turns from the thread's history.
func (c *Client) RollbackThread(ctx context.Context, threadID string, n int) error {
	return c.Call(ctx, "thread/rollback", map[string]any{"threadId": threadID, "numTurns": n}, nil)
}

// CompactThread asks Codex to compact the thread's context. The compaction
// runs as a turn whose notifications arrive on the thread's subscription.
func (c *Client) CompactThread(ctx context.Context, threadID string) error {
	return c.Call(ctx, "thread/compact/start", map[string]any{"threadId": threadID}, nil)
}

// ForkThread makes a new thread holding sourceID's history through the turn
// lastTurnID (inclusive) and returns its id. The source must not be running.
// A source that was archived is unarchived and the fork retried once.
func (c *Client) ForkThread(ctx context.Context, sourceID, lastTurnID string, p ThreadParams) (string, error) {
	params := p.wire()
	params["threadId"] = sourceID
	params["excludeTurns"] = true
	if lastTurnID != "" {
		params["lastTurnId"] = lastTurnID
	}
	var res struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	err := c.Call(ctx, "thread/fork", params, &res)
	if err != nil && archivedPattern.MatchString(err.Error()) {
		if uerr := c.Call(ctx, "thread/unarchive", map[string]any{"threadId": sourceID}, nil); uerr == nil {
			res.Thread.ID = ""
			err = c.Call(ctx, "thread/fork", params, &res)
		}
	}
	if err != nil {
		return "", fmt.Errorf("fork codex thread %s: %w", sourceID, err)
	}
	if res.Thread.ID == "" {
		return "", fmt.Errorf("codex thread/fork returned no thread id")
	}
	c.noteModel(res.Thread.ID, res.Model)
	c.MarkLoaded(res.Thread.ID)
	return res.Thread.ID, nil
}

// archivedPattern matches Codex's complaint about an archived thread.
var archivedPattern = regexp.MustCompile(`(?i)\bsession \S+ is archived\b|\bcodex unarchive\b`)

// RevertThread drops the thread's history from the turn beforeTurnID on (that
// turn and every later one). It changes the conversation only; files stay as
// they are. The thread must be loaded, and have paginated history.
func (c *Client) RevertThread(ctx context.Context, threadID, beforeTurnID string) error {
	return c.Call(ctx, "thread/revert", map[string]any{"threadId": threadID, "beforeTurnId": beforeTurnID}, nil)
}

// StartReview starts a code review turn on the thread. target is one of the
// protocol's review targets ({"type":"uncommittedChanges"}, …).
func (c *Client) StartReview(ctx context.Context, threadID string, target map[string]any) error {
	return c.Call(ctx, "review/start", map[string]any{"threadId": threadID, "target": target, "delivery": "inline"}, nil)
}

// UploadFeedback sends the thread and Codex's logs to OpenAI and returns the
// id support can look up.
func (c *Client) UploadFeedback(ctx context.Context, threadID, reason string) (string, error) {
	params := map[string]any{"classification": "bug", "includeLogs": true, "threadId": threadID}
	if reason != "" {
		params["reason"] = reason
	}
	var res struct {
		ThreadID string `json:"threadId"`
	}
	if err := c.Call(ctx, "feedback/upload", params, &res); err != nil {
		return "", err
	}
	return res.ThreadID, nil
}
