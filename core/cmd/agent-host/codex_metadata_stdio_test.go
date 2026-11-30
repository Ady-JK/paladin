package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func TestStdioShutdownCancelsCodexMetadataStartup(t *testing.T) {
	fake := buildFakeCodex(t)
	host := buildHost(t)
	for _, tc := range []struct {
		name, method string
		params       map[string]any
	}{
		{"status", "codexStatus", map[string]any{"deep": true}},
		{"models", "thinkingGet", map[string]any{"provider": "codex", "model": "fake-luna"}},
		{"skills", "codexSkills", map[string]any{}},
		{"threads", "codexThreads", map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gate, logPath := filepath.Join(dir, "gate"), filepath.Join(dir, "fake.log")
			t.Setenv("PALADIN_CODEX_BIN", fake)
			t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(dir, "missing-claude"))
			t.Setenv("PALADIN_SNAPSHOTS", "off")
			t.Setenv("PALADIN_FAKE_CODEX", "1")
			t.Setenv("PALADIN_FAKE_CODEX_SCENARIO", "metadata-stall")
			t.Setenv("PALADIN_FAKE_CODEX_HOLD_METHOD", "initialize")
			t.Setenv("PALADIN_FAKE_CODEX_REPLY_GATE", gate)
			t.Setenv("PALADIN_FAKE_CODEX_LOG", logPath)
			h := startLiveHost(t, host, filepath.Join(dir, "data"))
			defer func() {
				if err := atomicfile.Write(gate, nil); err != nil {
					t.Error(err)
				}
			}()
			id := h.send(tc.method, tc.params)
			deadline := time.Now().Add(5 * time.Second)
			for {
				data, _ := os.ReadFile(logPath)
				if strings.Contains(string(data), "initialize reply withheld") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("metadata startup did not reach the fake CLI gate")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := h.stdin.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-h.exited:
			case <-time.After(5 * time.Second):
				t.Fatal("host shutdown left Codex metadata startup pending")
			}
			if state := h.cmd.ProcessState; state == nil || !state.Success() {
				t.Fatalf("host exited unsuccessfully: %v", state)
			}
			response := h.waitLine("cancelled metadata response", func(line map[string]any) bool { return line["id"] == id })
			if tc.name == "skills" || tc.name == "threads" {
				if response["ok"] != false || response["error"] != context.Canceled.Error() {
					t.Fatalf("cancelled metadata error changed: %v", response)
				}
			} else {
				value, ok := response["result"].(map[string]any)
				if response["ok"] != true || !ok {
					t.Fatalf("metadata response changed: %v", response)
				}
				if tc.name == "status" {
					if value["installed"] != true || value["loggedIn"] != false || value["error"] != context.Canceled.Error() {
						t.Fatalf("cancelled status changed: %v", value)
					}
				} else if levels, ok := value["levels"].([]any); !ok || len(levels) != 0 || value["provider"] != "codex" || value["model"] != "fake-luna" {
					t.Fatalf("cancelled thinking view changed: %v", value)
				}
			}
			data, _ := os.ReadFile(logPath)
			if strings.Contains(string(data), "turn/start") || strings.Contains(string(data), "thread/start") {
				t.Fatal("metadata lookup started a model turn or session")
			}
		})
	}
}
