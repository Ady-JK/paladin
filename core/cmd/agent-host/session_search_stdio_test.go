package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/sessionindex"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestStdioSessionSearchRepairsSchemaAndReturnsIndexedHistory(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(dataDir, "missing-codex"))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dataDir, "missing-claude"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	store := transcript.NewStore(filepath.Join(dataDir, "sessions"))
	saved, err := store.Create(cwd, "fixture", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := saved.Append(transcript.RoleUser, "The saved note contains rescuedneedle for recall."); err != nil {
		t.Fatal(err)
	}
	indexPath := sessionindex.Path(dataDir)
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", indexPath)
	if err != nil {
		t.Fatal(err)
	}
	_, schemaErr := db.Exec(`CREATE VIEW docs AS SELECT 'fixture' AS text`)
	closeErr := db.Close()
	if schemaErr != nil || closeErr != nil {
		t.Fatalf("seed invalid schema: %v; close: %v", schemaErr, closeErr)
	}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"recall-fixture","function":{"name":"session_search","arguments":"{\"query\":\"rescuedneedle\",\"reason\":\"Recall the synthetic saved note\"}"}}]}}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Found the saved note."}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	host := startLiveHost(t, buildHost(t), dataDir)
	host.call("addProvider", map[string]string{"name": "local-recall", "apiUrl": model.URL, "apiKey": "local-test-only", "apiType": "openai"})
	host.call("setDefaultProvider", map[string]string{"name": "local-recall"})
	sid := host.call("openSession", map[string]any{"cwd": cwd})["result"].(map[string]any)["sessionId"].(string)
	host.call("submitChat", map[string]any{"sessionId": sid, "cwd": cwd, "message": "Search the saved notes.", "permissions": "full-access"})
	done := host.event("turn/done", sid, nil)["turn"].(map[string]any)
	if done["reply"] != "Found the saved note." || done["error"] != nil || requests.Load() != 2 {
		t.Fatalf("recall turn changed: %v; requests=%d", done, requests.Load())
	}
	host.mu.Lock()
	lines := append([]map[string]any(nil), host.lines...)
	host.mu.Unlock()
	var tool map[string]any
	for _, event := range lines {
		item, _ := event["tool"].(map[string]any)
		if event["sessionId"] == sid && event["event"] == "chat/tool" && item["name"] == "session_search" {
			tool = item
		}
	}
	if tool == nil || tool["status"] != "ok" {
		t.Fatalf("session search did not complete successfully: %v", tool)
	}
	raw, ok := tool["result"].(string)
	if !ok {
		t.Fatalf("session search returned no result: %v", tool)
	}
	var result struct {
		Source  string `json:"source"`
		Matches int    `json:"matches"`
		Results []struct {
			SessionID string `json:"sessionId"`
			Snippets  []struct {
				Text string `json:"text"`
			} `json:"snippets"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	if result.Source != "fts" || result.Matches != 1 || len(result.Results) != 1 || result.Results[0].SessionID != saved.Meta.SessionID || len(result.Results[0].Snippets) != 1 || !strings.Contains(result.Results[0].Snippets[0].Text, "rescuedneedle") {
		t.Fatalf("repaired index did not return the saved history: %s", raw)
	}
	stopLiveHost(t, host)
}
