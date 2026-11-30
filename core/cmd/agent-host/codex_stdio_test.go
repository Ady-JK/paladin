package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func buildFakeCodex(t *testing.T) string {
	t.Helper()
	name := "fake-codex.test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fake := filepath.Join(t.TempDir(), name)
	// TestMain serves the runtime's fake JSONL app-server, without running
	// tests, an installed Codex CLI or any external model/provider calls.
	if output, err := exec.Command("go", "test", "-c", "-o", fake, "../../internal/runtime").CombinedOutput(); err != nil {
		t.Fatalf("build fake Codex: %v\n%s", err, output)
	}
	return fake
}

func TestStdioCodexQuestionAnswerAndDismiss(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", buildFakeCodex(t))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dir, "missing-claude"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	t.Setenv("PALADIN_FAKE_CODEX", "1")
	t.Setenv("PALADIN_FAKE_CODEX_SCENARIO", "ask")
	bin := buildHost(t)
	for _, tc := range []struct {
		name    string
		dismiss bool
	}{{"answer", false}, {"dismiss", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := startLiveHost(t, bin, t.TempDir())
			cwd := t.TempDir()
			opened := h.call("openSession", map[string]any{"cwd": cwd, "harness": "codex", "model": "fake-luna"})["result"].(map[string]any)
			sid := opened["sessionId"].(string)
			h.call("submitChat", map[string]any{"sessionId": sid, "cwd": cwd, "provider": "codex", "model": "fake-luna", "message": "build it", "permissions": "full-access"})
			card := h.event("chat/tool", sid, func(event map[string]any) bool {
				tool, _ := event["tool"].(map[string]any)
				return tool["name"] == "ask" && tool["status"] == "running"
			})["tool"].(map[string]any)
			params := map[string]any{"sessionId": sid, "callId": card["id"]}
			method := "cancelAsk"
			if !tc.dismiss {
				method = "answerAsk"
				params["answers"] = []map[string]string{{"answer": "hello_world"}, {"answer": "main.py"}}
			}
			if response := h.call(method, params); response["result"] != true {
				t.Fatalf("question response changed: %v", response)
			}
			done := h.event("turn/done", sid, nil)["turn"].(map[string]any)
			if done["error"] != nil || done["persisted"] != true || (tc.dismiss && done["stopped"] != true) || (!tc.dismiss && done["reply"] != "thanks") {
				t.Fatalf("question turn changed: %v", done)
			}
			stopLiveHost(t, h)
		})
	}
}
