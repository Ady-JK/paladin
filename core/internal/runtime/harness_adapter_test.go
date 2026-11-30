package runtime

import (
	"reflect"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/harness"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestHarnessAdaptersPreserveReplyAndHistoryRouting(t *testing.T) {
	for _, tc := range []struct {
		name, message, display, result, userDisplay string
	}{
		{HarnessCodex,
			"<send_user_message_question_reply>\n" + `[{"answer":"B","question":"Pick one","questionItemId":"[\"request_user_input_async\",\"question\",0]"}]` + "\n</send_user_message_question_reply>",
			"> Pick one\n\nB", `{"answers":[{"answer":"B","question":"Pick one"}],"status":"answered"}`, "> Pick one\n\nB"},
		{HarnessClaude,
			`Answers to your questions: [{"question":"Pick one","answer":"B","selected":["B"]}]`,
			"Answered Claude's questions", `{"status":"pending"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ad := adapterFor(tc.name)
			if ad == nil || ad.Name() != tc.name {
				t.Fatalf("wrong adapter for %q: %v", tc.name, ad)
			}
			message, display := ad.QuestionReply("question", nil, []harness.Answer{{Question: "Pick one", Answer: "B", Selected: []string{"B"}}})
			if message != tc.message || display != tc.display {
				t.Fatalf("reply changed: message=%q display=%q", message, display)
			}
			name, id := harness.CardQuestion, "question"
			messages := []transcript.Message{
				{Role: transcript.RoleTool, Name: &name, ToolCallID: &id, Content: `{"status":"pending"}`},
				{Role: transcript.RoleUser, Content: message},
			}
			got := annotateHarness(transcript.Meta{Harness: &transcript.Harness{Name: tc.name}}, messages)
			if len(got) != 2 || got[0].Content != tc.result || got[1].Content != message || got[1].Display != tc.userDisplay {
				t.Fatalf("history routing changed: %+v", got)
			}
			if messages[0].Content != `{"status":"pending"}` || *messages[0].Name != harness.CardQuestion || *messages[0].ToolCallID != "question" || messages[1].Content != message || messages[1].Display != "" {
				t.Fatalf("annotation changed stored rows: %+v", messages)
			}
		})
	}
}

func TestHarnessUnrecognizedAdapterLeavesHistoryUnchanged(t *testing.T) {
	messages := []transcript.Message{{Role: transcript.RoleAssistant, Content: "saved answer"}}
	for _, name := range []string{"", "unregistered", "CODEX", " codex", "claude "} {
		if ad := adapterFor(name); ad != nil {
			t.Fatalf("unexpected adapter for %q: %v", name, ad)
		}
		got := annotateHarness(transcript.Meta{Harness: &transcript.Harness{Name: name}}, messages)
		if !reflect.DeepEqual(got, messages) {
			t.Fatalf("unknown harness %q changed history: %+v", name, got)
		}
	}
	if got := annotateHarness(transcript.Meta{}, messages); !reflect.DeepEqual(got, messages) {
		t.Fatalf("native session history changed: %+v", got)
	}
}
