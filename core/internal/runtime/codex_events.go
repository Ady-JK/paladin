package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/harness/codexadapter"
	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

// Live turns and saved history share these item handlers so text, reasoning
// and tool cards retain the same transcript boundaries in both paths.

// codexTool is one Codex item shown as a tool card.
type codexTool struct {
	id, name, args string
	result         string // set for a card built from a finished item
	output         strings.Builder
}

func (c *codexRun) send(chunk agent.ChatChunk) {
	chunk.SessionID = c.sessionID
	c.emit(chunk)
}

// flushText turns the text and thinking gathered so far into one assistant
// record, carrying calls when a tool follows it.
func (c *codexRun) flushText(calls []transcript.ToolCall) {
	text, reasoning := c.text.String(), strings.TrimSpace(c.reasoning.String())
	c.text.Reset()
	c.reasoning.Reset()
	if strings.TrimSpace(text) == "" && reasoning == "" && len(calls) == 0 {
		return
	}
	msg := transcript.Message{Role: transcript.RoleAssistant, Content: text, Reasoning: reasoning, CreatedAt: time.Now().UTC()}
	if len(calls) > 0 {
		msg.ToolCalls = &calls
	}
	c.records = append(c.records, msg)
	c.lastText = false
}

// handle applies one message; done is true when the turn is over.
func (c *codexRun) handle(m codex.Inbound) (done bool, err error) {
	p := codex.Decode(m.Params)
	if m.IsRequest() {
		return false, c.request(m, p)
	}
	// Messages about another turn (late ones from the one before) are not ours,
	// except that a background command of an earlier turn settles whenever it ends.
	if id := p.Str("turnId"); id != "" && c.turnID != "" && id != c.turnID {
		c.thread.noteLate(m.Method, p)
		return false, nil
	}
	switch m.Method {
	case "turn/started":
		if c.turnID == "" {
			c.turnID = p.Obj("turn").Str("id")
		}
	case "item/agentMessage/delta":
		c.agentDelta(p.Str("itemId"), p.Str("delta"))
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		key := p.Str("itemId")
		delta := p.Str("delta")
		if idx := p.Int("summaryIndex"); idx != c.summary[key] && c.reasoning.Len() > 0 {
			delta = "\n\n" + delta
			c.summary[key] = idx
		}
		c.reasoning.WriteString(delta)
		c.send(agent.ChatChunk{Reasoning: delta})
	case "item/started":
		c.itemStarted(p.Obj("item"))
	case "item/completed":
		c.itemCompleted(p.Obj("item"))
	case "item/commandExecution/outputDelta":
		if t := c.tools[p.Str("itemId")]; t != nil && t.output.Len() < codexToolOutputMax {
			t.output.WriteString(p.Str("delta"))
		}
	case "item/plan/delta":
		c.agentDelta(p.Str("itemId"), p.Str("delta"))
	case "turn/plan/updated":
		c.planUpdated(p)
	case "thread/tokenUsage/updated":
		c.usage(p.Obj("tokenUsage"))
	case "warning", "guardianWarning":
		c.notice("warning", p.Str("message"))
	case "configWarning", "deprecationNotice":
		c.notice("warning", strings.TrimSpace(p.Str("summary")+": "+p.Str("details")))
	case "model/rerouted":
		c.notice("info", fmt.Sprintf("Codex switched from %s to %s (%s)", p.Str("fromModel"), p.Str("toModel"), rerouteReason(p.Str("reason"))))
	case "mcpServer/startupStatus/updated":
		if p.Str("status") == "failed" {
			c.notice("warning", fmt.Sprintf("MCP server %s failed to start: %s", p.Str("name"), orDefault(p.Str("error"), "no reason given")))
		}
	case "hook/completed":
		c.hookDone(p.Obj("run"))
	case "error":
		if !boolField(p, "willRetry") {
			if msg := p.Obj("error").Str("message"); msg != "" {
				c.failure = msg
			}
		}
	case "turn/completed":
		turn := p.Obj("turn")
		if id := turn.Str("id"); id != "" && c.turnID != "" && id != c.turnID {
			return false, nil
		}
		c.status = turn.Str("status")
		if c.status == "failed" {
			if msg := turn.Obj("error").Str("message"); msg != "" {
				c.failure = msg
			}
			if c.failure == "" {
				c.failure = "Codex could not finish the turn"
			}
			return true, errors.New(c.failure)
		}
		return true, nil
	}
	return false, nil
}

// notice shows the user a short message in the turn.
func (c *codexRun) notice(kind, text string) {
	if text = strings.TrimRight(strings.TrimSpace(text), ":"); text != "" {
		c.send(agent.ChatChunk{Notice: &agent.ChatNotice{Kind: kind, Text: text}})
	}
}

// rerouteReason puts Codex's reroute reason in words.
func rerouteReason(reason string) string {
	if reason == "highRiskCyberActivity" {
		return "high-risk cyber activity"
	}
	return orDefault(reason, "no reason given")
}

// hookDone reports a hook that stopped the turn; the others need no word.
func (c *codexRun) hookDone(run codex.Raw) {
	if run.Str("status") != "stopped" {
		return
	}
	var reasons []string
	for _, e := range run.List("entries") {
		if e.Str("kind") == "stop" && strings.TrimSpace(e.Str("text")) != "" {
			reasons = append(reasons, strings.TrimSpace(e.Str("text")))
		}
	}
	text := fmt.Sprintf("A %s hook stopped the turn", run.Str("eventName"))
	if len(reasons) > 0 {
		text += ": " + strings.Join(reasons, "; ")
	}
	c.notice("warning", text)
}

func boolField(r codex.Raw, key string) bool {
	var b bool
	_ = json.Unmarshal(r[key], &b)
	return b
}

func (c *codexRun) agentDelta(itemID, delta string) {
	if delta == "" {
		return
	}
	shown := delta
	if c.streamed[itemID] == 0 {
		shown = c.separator() + delta
	}
	c.streamed[itemID] += len(delta)
	c.text.WriteString(shown)
	c.reply.WriteString(shown)
	c.lastText = true
	c.send(agent.ChatChunk{Delta: shown})
}

// separator keeps two consecutive Codex messages from running together.
func (c *codexRun) separator() string {
	if c.lastText && c.text.Len() > 0 {
		return "\n\n"
	}
	return ""
}

func (c *codexRun) itemStarted(item codex.Raw) {
	switch item.Str("type") {
	case "contextCompaction":
		c.compactionNotice("start")
		return
	case "enteredReviewMode":
		c.notice("info", "Codex started reviewing: "+orDefault(strings.TrimSpace(item.Str("review")), "the changes"))
		return
	case "agentMessage", "plan", "reasoning", "userMessage", "hookPrompt", "sleep", "functionCallOutput":
		return
	}
	t := c.toolFor(item)
	if t == nil {
		return
	}
	c.tools[t.id] = t
	if pid := item.Str("processId"); pid != "" && item.Str("type") == "commandExecution" {
		c.procMu.Lock()
		if c.procs == nil {
			c.procs = map[string]string{}
		}
		c.procs[t.id] = pid
		c.procMu.Unlock()
		// The command may outlive this turn; the thread keeps an eye on it.
		c.thread.watchCommand(t.id, pid)
	}
	c.send(agent.ChatChunk{Tool: &agent.ToolActivity{ID: t.id, Name: t.name, Arguments: t.args, Status: session.ToolRunning}})
}

func (c *codexRun) itemCompleted(item codex.Raw) {
	switch item.Str("type") {
	case "agentMessage":
		// A question asked without stopping the work is a card, not text.
		if card, ok := codexadapter.QuestionCard(item); ok {
			c.questionAsked(card)
			return
		}
		c.messageDone(item)
		return
	case "plan":
		c.messageDone(item)
		return
	case "exitedReviewMode":
		c.notice("info", "Codex finished its review")
		return
	case "contextCompaction":
		c.compactionNotice("done")
		return
	case "userMessage", "hookPrompt", "reasoning", "sleep", "functionCallOutput":
		return
	}
	if item.Str("type") == "fileChange" {
		c.patchDone(item)
		return
	}
	c.procMu.Lock()
	delete(c.procs, item.Str("id"))
	c.procMu.Unlock()
	c.thread.forgetCommand(item.Str("id"))
	t := c.tools[item.Str("id")]
	if t == nil {
		if t = c.toolFor(item); t == nil {
			return
		}
		c.tools[t.id] = t
	}
	result, failed := codexadapter.Outcome(item, t.output.String())
	c.finishTool(t, result, failed)
}

// messageDone makes sure a completed message is fully shown (a message can
// arrive without deltas) and kept.
func (c *codexRun) messageDone(item codex.Raw) {
	id, text := item.Str("id"), item.Str("text")
	if text == "" {
		return
	}
	if already := c.streamed[id]; already < len(text) {
		c.agentDelta(id, text[already:])
	}
}

func (c *codexRun) finishTool(t *codexTool, result string, failed bool) {
	status := session.ToolOK
	if failed {
		status = session.ToolFailed
	}
	c.send(agent.ChatChunk{Tool: &agent.ToolActivity{ID: t.id, Name: t.name, Arguments: t.args, Result: result, Status: status}})
	c.flushText([]transcript.ToolCall{{ID: t.id, Name: t.name, Arguments: t.args}})
	name, id := t.name, t.id
	c.records = append(c.records, transcript.Message{Role: transcript.RoleTool, Content: result,
		CreatedAt: time.Now().UTC(), ToolCallID: &id, Name: &name, IsError: failed})
	delete(c.tools, t.id)
}

// patchDone shows a finished file change the way Paladin shows its own
// edits: one write card per new file and one edit card per changed hunk, so
// the diff renders instead of raw patch text. The first card takes over the
// running card (and the approval card) of the item.
func (c *codexRun) patchDone(item codex.Raw) {
	id := item.Str("id")
	status := item.Str("status")
	failed := status == "failed" || status == "declined"
	var parts []*codexTool
	for _, card := range codexadapter.PatchCards(item) {
		parts = append(parts, &codexTool{name: card.Name, args: card.Args, result: card.Result})
	}
	delete(c.tools, id)
	if len(parts) == 0 {
		parts = []*codexTool{{name: "apply_patch", args: "{}", result: mustJSON(map[string]any{"status": status})}}
	}
	for i, t := range parts {
		t.id = id
		if i > 0 {
			t.id = fmt.Sprintf("%s#%d", id, i+1)
		}
		result := t.result
		if failed {
			msg := "the change failed"
			if status == "declined" {
				msg = "the user declined these changes"
			}
			result = mustJSON(map[string]any{"error": msg})
		}
		c.finishTool(t, result, failed)
	}
}

// closeOpenTools records what the turn ended on. A command Codex still has
// running on a process of its own is background work, not a failure: its card says
// so and the thread settles it when Codex reports how it ended. One that Codex
// stopped without saying how is unknown. Anything else the turn left open was cut off.
func (c *codexRun) closeOpenTools() {
	for _, t := range c.tools {
		if t.name == "shell" && c.status == "completed" {
			c.procMu.Lock()
			_, running := c.procs[t.id]
			c.procMu.Unlock()
			if running {
				t.args = codexadapter.BackgroundArgs(t.args)
				c.finishTool(t, codexadapter.RunningResult(t.output.String()), false)
				continue
			}
			c.finishTool(t, `{"status":"unknown"}`, false)
			continue
		}
		c.thread.forgetCommand(t.id)
		c.finishTool(t, `{"error":"interrupted before it finished"}`, true)
	}
}
