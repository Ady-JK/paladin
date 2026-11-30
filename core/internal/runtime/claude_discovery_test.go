package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func TestClaudeDiscoveryWorkerImportsAndStopsAtShutdown(t *testing.T) {
	rt, log := claudeRuntime(t)
	cwd := t.TempDir()
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "c0de0c0d-5e55-4c0a-a111-111111111111"
	data := fmt.Sprintf(`{"type":"user","uuid":"u1","parentUuid":null,"cwd":%q,"message":{"content":"Saved conversation"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","model":"claude-haiku-5-5","content":[{"type":"text","text":"Saved answer"}]}}
`, cwd)
	if err := atomicfile.Write(filepath.Join(dir, id+".jsonl"), []byte(data)); err != nil {
		t.Fatal(err)
	}
	rt.StartClaudeDiscovery()
	rt.StartClaudeDiscovery()
	log.waitFor(t, "background Claude discovery", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.Event == "sessions/changed" {
				return true
			}
		}
		return false
	})
	sessions, err := rt.ListSessions(cwd, 10)
	if err != nil || len(sessions) != 1 || sessions[0].Title != "Saved conversation" {
		t.Fatalf("discovered sessions = %+v, error = %v", sessions, err)
	}
	rows, err := rt.SessionHistory(sessions[0].SessionID, cwd)
	if err != nil || len(rows) != 2 || rows[1].Content != "Saved answer" {
		t.Fatalf("discovered history = %+v, error = %v", rows, err)
	}
	rt.ShutdownTurns(time.Second)
	rt.StartClaudeDiscovery() // A late window must not leave a new discovery worker.
	waitForClaudeDiscoveryStop(t, rt)
}

func TestClaudeDiscoveryStartCanRaceShutdown(t *testing.T) {
	rt, _ := claudeRuntime(t)
	start := make(chan struct{})
	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			<-start
			rt.StartClaudeDiscovery()
		}()
	}
	callers.Add(1)
	go func() {
		defer callers.Done()
		<-start
		rt.ShutdownTurns(time.Second)
	}()
	returned := make(chan struct{})
	go func() { callers.Wait(); close(returned) }()
	close(start)
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("discovery start and shutdown did not return")
	}
	if rt.sideCtx.Err() == nil {
		t.Fatal("shutdown left the discovery context active")
	}
	rt.StartClaudeDiscovery()
	waitForClaudeDiscoveryStop(t, rt)
}

func waitForClaudeDiscoveryStop(t *testing.T, rt *AgentRuntime) {
	t.Helper()
	done := make(chan struct{})
	go func() { rt.claudeDiscovery.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Claude discovery continued after shutdown")
	}
}
