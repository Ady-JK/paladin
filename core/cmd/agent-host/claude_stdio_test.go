package main

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func buildFakeClaude(t *testing.T) string {
	t.Helper()
	fake := filepath.Join(t.TempDir(), "fake-claude")
	if runtime.GOOS == "windows" {
		fake += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", fake, "../../internal/claude/testdata/fake").CombinedOutput(); err != nil {
		t.Fatalf("build fake Claude: %v\n%s", err, output)
	}
	return fake
}

func TestStdioClaudeCatalogQueriesDoNotStartTurns(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PALADIN_CLAUDE_BIN", buildFakeClaude(t))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude-config"))
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dir, "missing-codex"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	host := startLiveHost(t, buildHost(t), filepath.Join(dir, "data"))
	shallow := host.call("claudeStatus", nil)["result"].(map[string]any)
	if shallow["installed"] != true || shallow["loggedIn"] == true || len(shallow["models"].([]any)) != 0 {
		t.Fatalf("shallow status changed: %v", shallow)
	}
	status := host.call("claudeStatus", map[string]any{"deep": true})["result"].(map[string]any)
	models := status["models"].([]any)
	if status["installed"] != true || status["loggedIn"] != true || status["version"] != "2.1.326" || len(models) != 1 || models[0].(map[string]any)["id"] != "claude-haiku-5-5" {
		t.Fatalf("deep status changed: %v", status)
	}
	if got := host.call("claudeStatus", map[string]any{"deep": true})["result"]; !reflect.DeepEqual(got, status) {
		t.Fatalf("repeat status changed: %v", got)
	}
	want := []any{map[string]any{"name": "review", "description": "Review code", "argumentHint": "[target]"}}
	for _, cwd := range []string{t.TempDir(), t.TempDir(), ""} {
		for range 2 {
			if got := host.call("claudeCommands", map[string]any{"cwd": cwd})["result"]; !reflect.DeepEqual(got, want) {
				t.Fatalf("folder commands changed: %v", got)
			}
		}
	}
	thinking := host.call("thinkingGet", map[string]any{"provider": "claude", "model": "claude-haiku-5-5"})["result"].(map[string]any)
	if thinking["provider"] != "claude" || thinking["model"] != "claude-haiku-5-5" || !reflect.DeepEqual(thinking["levels"], []any{"low", "high"}) {
		t.Fatalf("catalog effort metadata changed: %v", thinking)
	}
	if turns := host.call("turns", nil)["result"].([]any); len(turns) != 0 {
		t.Fatalf("metadata queries started turns: %v", turns)
	}
	host.mu.Lock()
	lines := append([]map[string]any(nil), host.lines...)
	host.mu.Unlock()
	for _, line := range lines {
		if event, _ := line["event"].(string); strings.HasPrefix(event, "chat/") || strings.HasPrefix(event, "turn/") {
			t.Fatalf("metadata query emitted a turn event: %v", line)
		}
	}
	stopLiveHost(t, host)
}

func TestStdioClaudeTurnStreamsAndPersists(t *testing.T) {
	dir := t.TempDir()
	fake := buildFakeClaude(t)
	t.Setenv("PALADIN_CLAUDE_BIN", fake)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude-config"))
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dir, "missing-codex"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	bin := buildHost(t)
	data := filepath.Join(dir, "data")
	h := startLiveHost(t, bin, data)
	cwd := t.TempDir()
	opened := h.call("openSession", map[string]any{"cwd": cwd, "harness": "claude", "model": "claude-haiku-5-5"})["result"].(map[string]any)
	if opened["harness"] != "claude" || opened["provider"] != "claude" || opened["model"] != "claude-haiku-5-5" {
		t.Fatalf("Claude session view changed: %v", opened)
	}
	sid := opened["sessionId"].(string)
	for _, message := range []string{"hello", "again"} {
		h.call("submitChat", map[string]any{"sessionId": sid, "cwd": cwd, "provider": "claude", "model": "claude-haiku-5-5", "message": message, "permissions": "full-access"})
		done := h.event("turn/done", sid, func(event map[string]any) bool { return turnMessage(event) == message })["turn"].(map[string]any)
		if done["reply"] != "hello world" || done["error"] != nil || done["persisted"] != true {
			t.Fatalf("Claude turn changed: %v", done)
		}
	}
	var text strings.Builder
	h.mu.Lock()
	lines := append([]map[string]any(nil), h.lines...)
	h.mu.Unlock()
	for _, event := range lines {
		if event["event"] == "chat/delta" && event["sessionId"] == sid {
			text.WriteString(event["delta"].(string))
		}
	}
	if text.String() != "hello worldhello world" {
		t.Fatalf("Claude streamed text changed: %q", text.String())
	}
	params := map[string]any{"sessionId": sid, "cwd": cwd}
	history := h.call("sessionHistory", params)["result"].([]any)
	var rows []string
	for _, raw := range history {
		row := raw.(map[string]any)
		rows = append(rows, row["role"].(string)+":"+row["content"].(string))
	}
	if strings.Join(rows, ",") != "user:hello,assistant:hello world,user:again,assistant:hello world" {
		t.Fatalf("Claude transcript changed: %v", rows)
	}
	stopLiveHost(t, h)
	reopened := startLiveHost(t, bin, data)
	if got := reopened.call("sessionHistory", params)["result"]; !reflect.DeepEqual(got, history) {
		t.Fatalf("Claude transcript changed after restart:\ngot  %v\nwant %v", got, history)
	}
	stopLiveHost(t, reopened)
}
