package runtime

import (
	"reflect"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/harness"
	"github.com/Ady-JK/paladin/core/internal/harness/codexadapter"
	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestIndexedHistoryPagesMatchFullHistoryProjection(t *testing.T) {
	rt, _ := testRuntime(t)
	id, cwd := openCodex(t, rt)
	sess, err := rt.transcripts.Load(cwd, id)
	if err != nil {
		t.Fatal(err)
	}
	call := transcript.ToolCall{ID: "legacy-call", Name: "shell", Arguments: `{"command":"pwd"}`}
	question := transcript.ToolCall{ID: "question", Name: "agent_question", Arguments: `{"questions":[{"question":"Proceed?","options":["Yes"]}]}`}
	reply, _ := codexadapter.New().QuestionReply("question", []harness.Question{{Question: "Proceed?"}}, []harness.Answer{{Question: "Proceed?", Answer: "Yes"}})
	answer := func(text string) transcript.Message {
		return transcript.Message{Role: transcript.RoleAssistant, Content: text}
	}
	turns := []transcript.Turn{
		{Messages: []transcript.Message{transcript.UserMessage("first"), {Role: transcript.RoleAssistant, Reasoning: "think", ToolCalls: &[]transcript.ToolCall{call, question}}, {Role: transcript.RoleTool, Name: ptr("agent_question"), ToolCallID: ptr("question"), Content: `{"status":"pending"}`}, answer("first answer")}, Stats: &transcript.TurnStats{Tokens: 10}},
		{Messages: []transcript.Message{transcript.UserMessage("second"), {Role: transcript.RoleTool, Name: ptr("shell"), ToolCallID: ptr("legacy-call"), Content: `{"output":"here"}`}, answer("second answer")}, Stats: &transcript.TurnStats{Tokens: 20}},
		{Messages: []transcript.Message{{Role: transcript.RoleAssistant, Reasoning: "continuation"}, transcript.UserMessage("steer"), answer("partial")}, Stats: &transcript.TurnStats{Incomplete: true}},
		{Messages: []transcript.Message{{Role: transcript.RoleSystem, Content: "summary", Compaction: &transcript.Compaction{Reason: "auto"}}, {Role: transcript.RoleUser, Content: "replayed", Replay: true}}},
		{Messages: []transcript.Message{transcript.UserMessage(reply), answer("answered")}, Stats: &transcript.TurnStats{Tokens: 30}},
		{Messages: []transcript.Message{transcript.UserMessage("interrupted start"), answer("before continuation")}},
		{Messages: []transcript.Message{answer("partial continuation")}, Stats: &transcript.TurnStats{Incomplete: true}},
	}
	if err := sess.ReplaceTurns(turns); err != nil {
		t.Fatal(err)
	}
	// Avoid CLI repair in this pure projection comparison.
	rt.codexRepaired.Store(id, struct{}{})
	msgs, stats := transcript.Flatten(turns)
	for _, cut := range []int{-1, 0, 3, 7, len(msgs), len(msgs) + 1} {
		if cut >= 0 {
			sess.Meta.Revert = &transcript.Revert{Index: cut}
		} else {
			sess.Meta.Revert = nil
		}
		if err := sess.SaveMeta(); err != nil {
			t.Fatal(err)
		}
		visible := visibleMessages(sess.Meta, annotateHarness(sess.Meta, msgs))
		for limit := 1; limit <= 9; limit++ {
			for before := 0; before <= len(msgs)+3; before++ {
				want := session.HistoryPageStats(visible, stats, limit, before)
				if err := annotateProtection(sess, want.Messages, turns); err != nil {
					t.Fatal(err)
				}
				got, err := rt.SessionHistoryPage(id, cwd, limit, before)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("cut=%d limit=%d before=%d\ngot: %#v\nwant: %#v", cut, limit, before, got, want)
				}
			}
		}
	}
}
