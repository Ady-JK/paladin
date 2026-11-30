package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func TestStdioClaudeFileHistorySyncAndRestart(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(root, "missing-claude"))
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(root, "missing-codex"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	configDir := filepath.Join(root, "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	dir := filepath.Join(configDir, "projects", "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const threadID = "c0de0c0d-5e55-4c0a-a111-111111111111"
	cwd := t.TempDir()
	writeHistory := func(answer string) {
		t.Helper()
		data := fmt.Sprintf(`{"type":"user","uuid":"u1","parentUuid":null,"cwd":%q,"message":{"content":"Saved question"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","model":"claude-haiku-5-5","content":[{"type":"text","text":%q}]}}
`, cwd, answer)
		if err := atomicfile.Write(filepath.Join(dir, threadID+".jsonl"), []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	writeHistory("Original answer")
	bin := buildHost(t)
	dataDir := filepath.Join(root, "data")
	host := startLiveHost(t, bin, dataDir)
	opened := host.call("importClaudeSession", map[string]any{"threadId": threadID, "cwd": cwd})["result"].(map[string]any)
	if opened["harness"] != "claude" || opened["cwd"] != cwd {
		t.Fatalf("Claude import changed: %v", opened)
	}
	params := map[string]any{"sessionId": opened["sessionId"], "cwd": cwd}
	original := host.call("sessionHistory", params)["result"].([]any)
	if len(original) != 2 || original[1].(map[string]any)["content"] != "Original answer" {
		t.Fatalf("imported history changed: %v", original)
	}
	writeHistory("External update")
	if reply := host.call("syncSession", params); reply["result"] != true {
		t.Fatalf("file refresh did not report the change: %v", reply)
	}
	history := host.call("sessionHistory", params)["result"].([]any)
	if len(history) != 2 || history[0].(map[string]any)["content"] != "Saved question" || history[1].(map[string]any)["content"] != "External update" {
		t.Fatalf("synced history changed: %v", history)
	}
	if reply := host.call("syncSession", params); reply["result"] != false {
		t.Fatalf("unchanged refresh did not report a no-op: %v", reply)
	}
	writeHistory("Updated before reopening")
	if reply := host.call("openSession", params); reply["result"].(map[string]any)["sessionId"] != opened["sessionId"] {
		t.Fatalf("reopening changed the linked session: %v", reply)
	}
	host.event("session/refresh", opened["sessionId"].(string), nil)
	history = host.call("sessionHistory", params)["result"].([]any)
	if len(history) != 2 || history[1].(map[string]any)["content"] != "Updated before reopening" {
		t.Fatalf("background file refresh did not update the open chat: %v", history)
	}
	stopLiveHost(t, host)
	reopened := startLiveHost(t, bin, dataDir)
	if got := reopened.call("sessionHistory", params)["result"]; !reflect.DeepEqual(got, history) {
		t.Fatalf("file-synced history changed after restart:\ngot  %v\nwant %v", got, history)
	}
	if reply := reopened.call("syncSession", params); reply["result"] != false {
		t.Fatalf("saved checkpoint was not reused: %v", reply)
	}
	stopLiveHost(t, reopened)
}
