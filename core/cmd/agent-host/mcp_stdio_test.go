package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/mcp"
	"github.com/Ady-JK/paladin/core/internal/mcp/mcptest"
)

func TestStdioMCPReconfigureRemoveAndShutdown(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dataDir, "missing-codex"))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dataDir, "missing-claude"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	h := startLiveHost(t, buildHost(t), dataDir)
	setConfig := func(cfg mcp.ServerConfig) {
		t.Helper()
		text, err := json.Marshal(mcp.File{McpServers: map[string]mcp.ServerConfig{"fixture": cfg}})
		if err != nil {
			t.Fatal(err)
		}
		h.call("mcpSetConfig", map[string]any{"scope": "global", "text": string(text)})
	}
	ready := func(toolCount int) {
		t.Helper()
		h.waitLine("ready MCP fixture", func(event map[string]any) bool {
			s, _ := event["server"].(map[string]any)
			tools, _ := s["tools"].([]any)
			return event["event"] == "mcp/status" && s["name"] == "fixture" && s["scope"] == "global" && s["state"] == "ready" && len(tools) == toolCount
		})
	}
	cfg := mcp.ServerConfig{Command: mcptest.Dummy(t)}
	setConfig(cfg)
	ready(8)
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"grow-fixture","function":{"name":"mcp__fixture__grow","arguments":"{}"}}]}}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"MCP refresh completed."}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	h.call("addProvider", map[string]string{"name": "mock", "apiUrl": model.URL, "apiKey": "local-test-only", "apiType": "openai"})
	h.call("setDefaultProvider", map[string]string{"name": "mock"})
	cwd := t.TempDir()
	sid := h.call("openSession", map[string]any{"cwd": cwd})["result"].(map[string]any)["sessionId"].(string)
	h.call("submitChat", map[string]any{"sessionId": sid, "cwd": cwd, "message": "grow the fixture", "permissions": "full-access"})
	done := h.event("turn/done", sid, nil)["turn"].(map[string]any)
	if done["reply"] != "MCP refresh completed." || requests.Load() != 2 {
		t.Fatalf("MCP grow turn: %v (model calls %d)", done, requests.Load())
	}
	ready(9) // grow announces tools/list_changed; the manager must refresh its list
	// Changing the filter replaces this server. A one-tool ready event cannot
	// be satisfied by the original server's retained ready events.
	cfg.AllowedTools = []string{"echo"}
	setConfig(cfg)
	ready(1)
	h.call("mcpRestart", map[string]any{"scope": "global", "name": "fixture"})
	// Read current state after restart; a retained ready event from before
	// the request cannot establish that the replacement is usable.
	deadline := time.Now().Add(5 * time.Second)
	for {
		overview := h.call("mcpList", nil)["result"].(map[string]any)
		list, _ := overview["servers"].([]any)
		if len(list) == 1 {
			s, _ := list[0].(map[string]any)
			tools, _ := s["tools"].([]any)
			if s["name"] == "fixture" && s["state"] == "ready" && len(tools) == 1 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("restarted MCP server did not become ready: %v", overview)
		}
		time.Sleep(10 * time.Millisecond)
	}
	result := h.call("mcpRemove", map[string]any{"scope": "global", "name": "fixture"})["result"].(map[string]any)
	if list, ok := result["servers"].([]any); !ok || len(list) != 0 {
		t.Fatalf("removed server remains in overview: %v", result)
	}
	h.waitLine("removed MCP fixture", func(event map[string]any) bool {
		s, _ := event["server"].(map[string]any)
		return event["event"] == "mcp/status" && s["name"] == "fixture" && s["state"] == "removed"
	})
	saved := h.call("mcpConfig", map[string]any{"scope": "global"})["result"].(map[string]any)
	text, ok := saved["text"].(string)
	if !ok || saved["exists"] != true {
		t.Fatalf("saved MCP config: %v", saved)
	}
	file, err := mcp.ParseFile([]byte(text))
	if err != nil || len(file.McpServers) != 0 {
		t.Fatalf("removed config: %q, %v", text, err)
	}
	if err := h.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("host did not exit after MCP reconfiguration and removal")
	}
	if status := h.cmd.ProcessState; status == nil || !status.Success() {
		t.Fatalf("host exited unsuccessfully: %v", status)
	}
}
