package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStdioCodexTurnStreamsAndPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", buildFakeCodex(t))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dir, "missing-claude"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	t.Setenv("PALADIN_FAKE_CODEX", "1")
	t.Setenv("PALADIN_FAKE_CODEX_SCENARIO", "chat")
	bin := buildHost(t)
	data := filepath.Join(dir, "data")
	h := startLiveHost(t, bin, data)
	cwd := t.TempDir()
	opened := h.call("openSession", map[string]any{"cwd": cwd, "harness": "codex", "model": "fake-luna"})["result"].(map[string]any)
	sid := opened["sessionId"].(string)
	h.call("submitChat", map[string]any{"sessionId": sid, "cwd": cwd, "provider": "codex", "model": "fake-luna", "message": "list files", "permissions": "full-access"})
	done := h.event("turn/done", sid, nil)["turn"].(map[string]any)
	if done["reply"] != "Looking now.Done." || done["error"] != nil || done["persisted"] != true {
		t.Fatalf("Codex turn changed: %v", done)
	}
	var text, reasoning strings.Builder
	var tools []string
	h.mu.Lock()
	lines := append([]map[string]any(nil), h.lines...)
	h.mu.Unlock()
	for _, event := range lines {
		if event["sessionId"] != sid {
			continue
		}
		if delta, ok := event["delta"].(string); ok {
			text.WriteString(delta)
		}
		if delta, ok := event["reasoning"].(string); ok {
			reasoning.WriteString(delta)
		}
		if tool, ok := event["tool"].(map[string]any); ok {
			tools = append(tools, tool["name"].(string)+":"+tool["status"].(string))
		}
	}
	if text.String() != done["reply"] || reasoning.String() != "thinking" || strings.Join(tools, ",") != "shell:running,shell:ok" {
		t.Fatalf("Codex event stream changed: text=%q reasoning=%q tools=%v", text.String(), reasoning.String(), tools)
	}
	params := map[string]any{"sessionId": sid, "cwd": cwd}
	history := h.call("sessionHistory", params)["result"].([]any)
	var rows []string
	for _, raw := range history {
		row := raw.(map[string]any)
		rows = append(rows, row["role"].(string)+":"+row["content"].(string))
	}
	if len(rows) != 5 || rows[0] != "user:list files" || rows[1] != "assistant:thinking" || rows[2] != "assistant:Looking now." || rows[4] != "assistant:Done." {
		t.Fatalf("Codex transcript changed: %v", rows)
	}
	tool := history[3].(map[string]any)
	if tool["role"] != "tool" || tool["name"] != "shell" || !strings.Contains(tool["content"].(string), `"output":"a.txt\n"`) {
		t.Fatalf("Codex shell result changed: %v", tool)
	}
	stopLiveHost(t, h)
	reopened := startLiveHost(t, bin, data)
	if got := reopened.call("sessionHistory", params)["result"]; !reflect.DeepEqual(got, history) {
		t.Fatalf("Codex transcript changed after restart:\ngot  %v\nwant %v", got, history)
	}
	stopLiveHost(t, reopened)
}
