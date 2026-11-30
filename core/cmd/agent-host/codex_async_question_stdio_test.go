package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestStdioCodexAsyncQuestionReplyRouting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", buildFakeCodex(t))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dir, "missing-claude"))
	t.Setenv("PALADIN_FAKE_CODEX", "1")
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	bin := buildHost(t)
	for _, tc := range []struct {
		name, scenario string
		live           bool
	}{{"idle", "async-question", false}, {"live", "async-question-hold", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PALADIN_FAKE_CODEX_SCENARIO", tc.scenario)
			h := startLiveHost(t, bin, t.TempDir())
			cwd := t.TempDir()
			opened := h.call("openSession", map[string]any{"cwd": cwd, "harness": "codex", "model": "fake-luna"})["result"].(map[string]any)
			sid := opened["sessionId"].(string)
			request := map[string]any{"sessionId": sid, "cwd": cwd, "provider": "codex", "model": "fake-luna", "message": "ask me", "permissions": "full-access"}
			first := h.call("submitChat", request)["result"].(map[string]any)
			card := h.event("chat/tool", sid, func(event map[string]any) bool {
				tool, _ := event["tool"].(map[string]any)
				return tool["name"] == "agent_question" && tool["status"] == "ok"
			})["tool"].(map[string]any)
			if !tc.live {
				h.event("turn/done", sid, func(event map[string]any) bool { return event["turnId"] == first["turnId"] })
			}
			request["callId"] = card["id"]
			request["answers"] = []map[string]string{{"question": "Pick", "answer": "B"}, {"question": "Why?", "answer": "because"}}
			answer := h.call("answerQuestion", request)["result"].(map[string]any)
			if (answer["turnId"] == first["turnId"]) != tc.live {
				t.Fatalf("question reply used the wrong turn: first=%v answer=%v", first, answer)
			}
			done := h.event("turn/done", sid, func(event map[string]any) bool { return event["turnId"] == answer["turnId"] })["turn"].(map[string]any)
			if done["error"] != nil || done["persisted"] != true {
				t.Fatalf("question reply did not persist: %v", done)
			}
			history := h.call("sessionHistory", map[string]any{"sessionId": sid, "cwd": cwd})["result"].([]any)
			answered, displayed := false, false
			for _, raw := range history {
				row := raw.(map[string]any)
				content, _ := row["content"].(string)
				if row["role"] == "user" && strings.Contains(content, "> Pick\n\nB\n\n> Why?\n\nbecause") {
					displayed = true
				}
				if row["role"] != "tool" || row["toolCallId"] != card["id"] {
					continue
				}
				var result struct {
					Status  string
					Answers []struct{ Question, Answer string }
				}
				if err := json.Unmarshal([]byte(content), &result); err != nil || result.Status != "answered" || len(result.Answers) != 2 || result.Answers[0].Answer != "B" || result.Answers[1].Answer != "because" {
					t.Fatalf("question card did not settle: %s, %v", content, err)
				}
				answered = true
			}
			if !answered || !displayed {
				t.Fatalf("reply lost its card or display text: answered=%v displayed=%v history=%v", answered, displayed, history)
			}
			stopLiveHost(t, h)
		})
	}
}
