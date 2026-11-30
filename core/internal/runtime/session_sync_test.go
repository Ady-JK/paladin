package runtime

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/media"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestSessionSyncLeavesUnlinkedHistoryUnchanged(t *testing.T) {
	for _, name := range []string{"native", "unknown", HarnessCodex, HarnessClaude} {
		t.Run(name, func(t *testing.T) {
			rt, _ := testRuntime(t)
			t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
			missing := filepath.Join(t.TempDir(), "missing-agent")
			t.Setenv("PALADIN_CODEX_BIN", missing)
			t.Setenv("PALADIN_CLAUDE_BIN", missing)
			sess, err := rt.transcripts.Create(t.TempDir(), "fixture", "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if name != "native" {
				sess.Meta.Harness = &transcript.Harness{Name: name}
				if name == "unknown" {
					sess.Meta.Harness.ThreadID = "unrecognized-thread"
				}
				if err := sess.SaveMeta(); err != nil {
					t.Fatal(err)
				}
			}
			before := []transcript.Turn{{Messages: []transcript.Message{transcript.UserMessage("Local history")}}}
			if err := sess.ReplaceTurns(before); err != nil {
				t.Fatal(err)
			}
			if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || changed {
				t.Fatalf("unlinked refresh = %v, %v", changed, err)
			}
			after, err := sess.HistoryTurns()
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("unlinked history changed: %+v, %v", after, err)
			}
		})
	}
}

func TestSessionSyncChecksRunningTurnBeforeLoadingHistory(t *testing.T) {
	rt, _ := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	hub, runs, _ := newTestHub(t, 1)
	rt.hub = hub
	_, done := submit(t, hub, "no-transcript", "running")
	runs.waitStarted(t, "running")
	if changed, err := rt.SyncSession("no-transcript", t.TempDir()); err != nil || changed {
		t.Fatalf("running session was loaded or refreshed: %v, %v", changed, err)
	}
	runs.finish("running")
	awaitTurn(t, done)
}

func TestSessionSyncReturnsMissingHistoryError(t *testing.T) {
	rt, _ := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	if changed, err := rt.SyncSession("missing", t.TempDir()); err == nil || changed {
		t.Fatalf("missing session refresh = %v, %v", changed, err)
	}
}

func writeClaudeSyncHistory(t *testing.T, file, cwd, answer string) {
	t.Helper()
	data := fmt.Sprintf(`{"type":"user","uuid":"u1","parentUuid":null,"cwd":%q,"message":{"content":"Saved question"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","model":"claude-haiku-5-5","content":[{"type":"text","text":%q}]}}
`, cwd, answer)
	if err := atomicfile.Write(file, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func linkedClaudeSyncFixture(t *testing.T) (*AgentRuntime, transcript.Session, string) {
	t.Helper()
	rt, _ := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(root, "missing-codex"))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(root, "missing-claude"))
	cwd := t.TempDir()
	sess, err := rt.transcripts.Create(cwd, HarnessClaude, "claude-haiku-5-5")
	if err != nil {
		t.Fatal(err)
	}
	const threadID = "c0de0c0d-5e55-4c0a-a111-111111111111"
	sess.Meta.Harness = &transcript.Harness{Name: HarnessClaude, ThreadID: threadID}
	if err := sess.SaveMeta(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "projects", "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, threadID+".jsonl")
	writeClaudeSyncHistory(t, file, cwd, "External answer")
	return rt, sess, file
}

func TestClaudeSessionSyncReconcilesFilesAndPreservesLocalMetadata(t *testing.T) {
	rt, sess, file := linkedClaudeSyncFixture(t)
	user := transcript.UserMessage("Saved question")
	user.HarnessTurn, user.Display = "u1", "Local display"
	user.Attachments = []media.Attachment{{Name: "fixture.png", Path: filepath.Join(sess.Meta.Cwd, "fixture.png")}}
	stats := &transcript.TurnStats{DurationMs: 42, Tokens: 4}
	if err := sess.ReplaceTurns([]transcript.Turn{{Messages: []transcript.Message{user}, Stats: stats}}); err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"External answer", "Updated answer"} {
		writeClaudeSyncHistory(t, file, sess.Meta.Cwd, answer)
		if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || !changed {
			t.Fatalf("Claude refresh = %v, %v", changed, err)
		}
		turns, err := sess.HistoryTurns()
		if err != nil || len(turns) != 1 || len(turns[0].Messages) != 2 {
			t.Fatalf("Claude projection = %+v, %v", turns, err)
		}
		got := turns[0]
		if got.Messages[0].Content != user.Content || got.Messages[0].HarnessTurn != "u1" || got.Messages[1].Content != answer {
			t.Fatalf("Claude conversation changed: %+v", got.Messages)
		}
		if got.Messages[0].Display != user.Display || !reflect.DeepEqual(got.Messages[0].Attachments, user.Attachments) || !reflect.DeepEqual(got.Stats, stats) {
			t.Fatalf("local metadata was lost: %+v", got)
		}
		checkpoint := filepath.Join(sess.Dir, "claude-sync.json")
		before, err := os.ReadFile(checkpoint)
		if err != nil || len(before) != 32 {
			t.Fatalf("Claude checkpoint changed format: %x, %v", before, err)
		}
		if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || changed {
			t.Fatalf("unchanged Claude history was rewritten: %v, %v", changed, err)
		}
		after, err := sess.HistoryTurns()
		if err != nil || !reflect.DeepEqual(after, turns) {
			t.Fatalf("repeat refresh changed history: %+v, %v", after, err)
		}
		afterCheckpoint, err := os.ReadFile(checkpoint)
		if err != nil || !bytes.Equal(before, afterCheckpoint) {
			t.Fatalf("repeat refresh changed checkpoint: %x, %v", afterCheckpoint, err)
		}
	}
}

func TestClaudeSessionSyncLeavesRevertedHistoryUnchanged(t *testing.T) {
	rt, sess, _ := linkedClaudeSyncFixture(t)
	sess.Meta.Revert = &transcript.Revert{Index: 1}
	if err := sess.SaveMeta(); err != nil {
		t.Fatal(err)
	}
	if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || changed {
		t.Fatalf("reverted session was refreshed: %v, %v", changed, err)
	}
	turns, err := sess.HistoryTurns()
	if err != nil || len(turns) != 0 {
		t.Fatalf("reverted history changed: %+v, %v", turns, err)
	}
	if _, err := os.Stat(filepath.Join(sess.Dir, "claude-sync.json")); !os.IsNotExist(err) {
		t.Fatalf("reverted refresh wrote a checkpoint: %v", err)
	}
}

func TestClaudeSessionSyncSourceErrorsLeaveLocalHistoryUnchanged(t *testing.T) {
	for _, source := range []string{"missing", "malformed"} {
		t.Run(source, func(t *testing.T) {
			rt, sess, file := linkedClaudeSyncFixture(t)
			if source == "missing" {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			} else if err := atomicfile.Write(file, []byte("invalid JSON\n{}\n")); err != nil {
				t.Fatal(err)
			}
			if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err == nil || changed {
				t.Fatalf("invalid external history refresh = %v, %v", changed, err)
			}
			turns, err := sess.HistoryTurns()
			if err != nil || len(turns) != 0 {
				t.Fatalf("source failure changed local history: %+v, %v", turns, err)
			}
			if _, err := os.Stat(filepath.Join(sess.Dir, "claude-sync.json")); !os.IsNotExist(err) {
				t.Fatalf("source failure wrote a checkpoint: %v", err)
			}
		})
	}
}

func TestClaudeSessionSyncLeavesLiveClientHistoryOwned(t *testing.T) {
	rt, _ := claudeRuntime(t)
	id, cwd := openClaude(t, rt)
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "hello", "full-access")); final.Error != "" {
		t.Fatal(final.Error)
	}
	before, err := rt.SessionHistory(id, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := rt.SyncSession(id, cwd); err != nil || changed {
		t.Fatalf("live Claude client lost history ownership: %v, %v", changed, err)
	}
	select {
	case <-rt.claudeThread(id).client.Done():
		t.Fatal("history refresh retired the live Claude client")
	default:
	}
	after, err := rt.SessionHistory(id, cwd)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("live Claude history changed: %+v, %v", after, err)
	}
}
