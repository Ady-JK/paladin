//go:build unix

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

// A nonblocking writer opens only once the host has opened its reader. Keeping
// this writer open holds ReadSession before EOF until shutdown is observable.
func openHistoryPipeWriter(t *testing.T, path string) *os.File {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		writer, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0o600)
		if err == nil {
			t.Cleanup(func() { _ = writer.Close() })
			return writer
		}
		if !errors.Is(err, syscall.ENXIO) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("host did not open the external-history pipe")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStdioShutdownCancelsClaudeFileHistoryBeforePersistence(t *testing.T) {
	root, cwd, dataDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(root, "missing-claude"))
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(root, "missing-codex"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	const threadID = "c0de0c0d-5e55-4c0a-a111-111111111111"
	dir := filepath.Join(root, "projects", "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, threadID+".jsonl")
	history := func(answer string) string {
		return fmt.Sprintf(`{"type":"user","uuid":"u1","parentUuid":null,"cwd":%q,"message":{"content":"Saved question"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","model":"claude-haiku-5-5","content":[{"type":"text","text":%q}]}}
`, cwd, answer)
	}
	if err := atomicfile.Write(path, []byte(history("Saved answer"))); err != nil {
		t.Fatal(err)
	}
	model, _ := holdModel(t)
	host := startLiveHost(t, buildHost(t), dataDir)
	opened := host.call("importClaudeSession", map[string]string{"threadId": threadID, "cwd": cwd})["result"].(map[string]any)
	sid := opened["sessionId"].(string)
	params := map[string]string{"sessionId": sid, "cwd": cwd}
	if response := host.call("syncSession", params); response["result"] != true {
		t.Fatalf("initial checkpoint was not saved: %v", response)
	}
	saved, err := transcript.NewStore(filepath.Join(dataDir, "sessions")).Load(cwd, sid)
	if err != nil {
		t.Fatal(err)
	}
	before, err := saved.HistoryTurns()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := filepath.Join(saved.Dir, "claude-sync.json")
	beforeCheckpoint, err := os.ReadFile(checkpoint)
	if err != nil || len(beforeCheckpoint) != 32 {
		t.Fatalf("initial checkpoint: %x, %v", beforeCheckpoint, err)
	}
	host.call("addProvider", map[string]string{"name": "local-stop", "apiUrl": model.URL, "apiKey": "local-test-only", "apiType": "openai"})
	host.call("setDefaultProvider", map[string]string{"name": "local-stop"})
	native := host.call("openSession", map[string]string{"cwd": cwd})["result"].(map[string]any)["sessionId"].(string)
	host.call("submitChat", map[string]string{"sessionId": native, "cwd": cwd, "message": "Wait for shutdown"})
	host.event("chat/delta", native, nil)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	requestID := host.send("syncSession", params)
	writer := openHistoryPipeWriter(t, path)
	if _, err := writer.WriteString(history("External answer read during shutdown")); err != nil {
		t.Fatal(err)
	}
	if err := host.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	// Runtime shutdown cancels sideCtx before stopping the native turn. Its
	// stopped event proves cancellation happened while file EOF was withheld.
	host.event("turn/done", native, func(event map[string]any) bool {
		turn, _ := event["turn"].(map[string]any)
		return turn["stopped"] == true
	})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	response := host.waitLine("cancelled file-history response", func(line map[string]any) bool { return line["id"] == requestID })
	if response["ok"] != false || !strings.Contains(fmt.Sprint(response["error"]), "context canceled") {
		t.Errorf("cancelled file-history request = %v", response)
	}
	select {
	case <-host.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("host did not exit after the file read finished")
	}
	if state := host.cmd.ProcessState; state == nil || !state.Success() {
		t.Fatalf("host exited unsuccessfully: %v", state)
	}
	after, err := saved.HistoryTurns()
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("shutdown changed the saved Claude conversation: %+v, %v", after, err)
	}
	afterCheckpoint, err := os.ReadFile(checkpoint)
	if err != nil || !bytes.Equal(afterCheckpoint, beforeCheckpoint) {
		t.Errorf("shutdown changed the saved Claude checkpoint: %x, %v", afterCheckpoint, err)
	}
}
