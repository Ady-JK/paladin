package runtime

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/tools"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestSessionSearchSeesChangesThroughoutRuntime(t *testing.T) {
	rt := recallRuntime(t)
	ws := t.TempDir()
	search, ok := rt.tools.Get("session_search")
	if !ok {
		t.Fatal("session_search missing")
	}
	query := func(word string) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"query": word})
		out, err := search.Call(raw, &tools.ToolCtx{Workspace: ws})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if strings.Contains(query("orion"), `"sessionId"`) {
		t.Fatal("unexpected initial match")
	}
	sess, err := rt.transcripts.Create(ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Append(transcript.RoleUser, "orion nebula"); err != nil {
		t.Fatal(err)
	}
	if out := query("orion"); !strings.Contains(out, sess.Meta.SessionID) {
		t.Fatalf("new session missing: %s", out)
	}
	if err := sess.Append(transcript.RoleAssistant, "pegasus galaxy"); err != nil {
		t.Fatal(err)
	}
	if out := query("pegasus"); !strings.Contains(out, sess.Meta.SessionID) {
		t.Fatalf("new message missing: %s", out)
	}
	if err := rt.transcripts.Delete(ws, sess.Meta.SessionID); err != nil {
		t.Fatal(err)
	}
	if out := query("pegasus"); strings.Contains(out, sess.Meta.SessionID) {
		t.Fatalf("deleted session remains: %s", out)
	}
	// Host shutdown stops turns before draining already admitted RPCs. Recall
	// must still refresh and use FTS while those requests finish.
	rt.ShutdownTurns(time.Second)
	saved, err := rt.transcripts.Create(ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saved.Append(transcript.RoleUser, "shutdownrecallword"); err != nil {
		t.Fatal(err)
	}
	if out := query("shutdownrecallword"); !strings.Contains(out, saved.Meta.SessionID) || !strings.Contains(out, `"source":"fts"`) {
		t.Fatalf("turn shutdown changed indexed recall: %s", out)
	}
}

func TestConcurrentSessionSearchesSeeLatestSession(t *testing.T) {
	rt := recallRuntime(t)
	ws := t.TempDir()
	sess, err := rt.transcripts.Create(ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Append(transcript.RoleUser, "concurrentfreshword"); err != nil {
		t.Fatal(err)
	}
	search, ok := rt.tools.Get("session_search")
	if !ok {
		t.Fatal("session_search missing")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := search.Call(json.RawMessage(`{"query":"concurrentfreshword"}`), &tools.ToolCtx{Workspace: ws})
			if err != nil || !strings.Contains(out, sess.Meta.SessionID) {
				t.Errorf("concurrent search: %s %v", out, err)
			}
		}()
	}
	wg.Wait()
}

func recallRuntime(t *testing.T) *AgentRuntime {
	t.Helper()
	rt, _ := testRuntime(t)
	t.Cleanup(func() {
		rt.ShutdownTurns(time.Second)
		if err := rt.ReleaseSessionIndex(); err != nil {
			t.Error(err)
		}
	})
	return rt
}

func TestReleaseSessionIndexClosesItOnceAndRecallFallsBackToScan(t *testing.T) {
	rt, _ := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	ws := t.TempDir()
	sess, err := rt.transcripts.Create(ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Append(transcript.RoleUser, "releasedrecallword"); err != nil {
		t.Fatal(err)
	}
	search, ok := rt.tools.Get("session_search")
	if !ok {
		t.Fatal("session_search missing")
	}
	query := func() string {
		t.Helper()
		out, err := search.Call(json.RawMessage(`{"query":"releasedrecallword"}`), &tools.ToolCtx{Workspace: ws})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := query(); !strings.Contains(out, `"source":"fts"`) {
		t.Fatalf("recall before release did not use the index: %s", out)
	}
	if err := rt.ReleaseSessionIndex(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := rt.ReleaseSessionIndex(); err != nil {
		t.Fatalf("a second release must be a no-op: %v", err)
	}
	if out := query(); !strings.Contains(out, sess.Meta.SessionID) || !strings.Contains(out, `"source":"scan"`) {
		t.Fatalf("recall after release did not fall back to scanning: %s", out)
	}
}
