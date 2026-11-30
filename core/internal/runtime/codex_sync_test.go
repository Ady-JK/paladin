package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/media"
	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestCodexCompactionProjectionKeepsTheCommandAcrossSync(t *testing.T) {
	raw := codex.Decode([]byte(`{"id":"tu-c","status":"completed","items":[{"type":"contextCompaction","id":"cc-1"}]}`))
	user := transcript.UserMessage("/compact")
	user.HarnessTurn = "tu-c"
	stats := &transcript.TurnStats{DurationMs: 1234}
	// Reproject old sessions too: the old projection saved ordinary reply
	// text and hashed only Codex's source, without a projection version.
	encoded, _ := json.Marshal(raw)
	seen := map[string][32]byte{"tu-c": sha256.Sum256(encoded)}
	turns := []transcript.Turn{{Messages: []transcript.Message{user,
		{Role: transcript.RoleAssistant, Content: "Context compacted."}}, Stats: stats}}
	for range 2 {
		turns, seen = reconcileCodexTurns(turns, []codex.Raw{raw}, seen)
		if len(turns) != 1 || len(turns[0].Messages) != 2 || turns[0].Stats != stats {
			t.Fatalf("compaction turn lost or duplicated: %+v", turns)
		}
		msgs := turns[0].Messages
		if msgs[0].Content != "/compact" || msgs[0].HarnessTurn != "tu-c" || !msgs[1].IsCompaction() || msgs[1].Content != "" {
			t.Fatalf("expected command and durable divider: %+v", msgs)
		}
	}
}

func TestImportedCodexCompactionSplitsSurroundingText(t *testing.T) {
	raw := codex.Decode([]byte(`{"items":[{"type":"agentMessage","id":"before","text":"Before."},{"type":"contextCompaction","id":"cc-1"},{"type":"agentMessage","id":"after","text":"After."}]}`))
	msgs := codexTurnMessages(raw)
	if len(msgs) != 3 || msgs[0].Content != "Before." || !msgs[1].IsCompaction() || msgs[1].Content != "" || msgs[2].Content != "After." {
		t.Fatalf("compaction must separate the surrounding text: %+v", msgs)
	}
}

func TestCodexCompactionSurvivesHistorySyncAndReopen(t *testing.T) {
	rt, _, _ := codexRuntime(t, "chat")
	path := filepath.Join(t.TempDir(), "codex-history.json")
	t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
	id, cwd := openCodex(t, rt)
	codexReply(t, rt, id, cwd, "/compact")
	sess, err := rt.transcripts.Load(cwd, id)
	if err != nil {
		t.Fatal(err)
	}
	raw := codex.Decode([]byte(`{"id":"tu-c","status":"completed","items":[{"type":"contextCompaction","id":"cc-1"}]}`))
	data, _ := json.Marshal(map[string][]codex.Raw{sess.Meta.Harness.ThreadID: {raw}})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rt.codexSync.Delete(id) // reload the saved checkpoint as on app restart
		if _, err := rt.OpenSession(id, cwd); err != nil {
			t.Fatal(err)
		}
		rows, err := rt.SessionHistory(id, cwd)
		if err != nil || len(rows) != 2 || rows[0].Content != "/compact" || derefString(rows[1].Kind) != "compaction" || rows[1].Content != "" {
			t.Fatalf("command and divider did not survive sync/reopen: %+v, %v", rows, err)
		}
	}
}

func writeCodexHistory(t *testing.T, path string, turns []any) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"th-old": turns})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexSyncUpdatesTurnsOnceAndFollowsExternalRewind(t *testing.T) {
	rt, _, _ := codexRuntime(t, "chat")
	cwd := t.TempDir()
	t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
	path := filepath.Join(t.TempDir(), "codex-history.json")
	t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
	turns := []any{externalCodexTurn("tu-ext", "Partial answer")}
	writeCodexHistory(t, path, turns)
	opened, err := rt.ImportCodexThread("th-old", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SyncSession(opened.SessionID, cwd); err != nil {
		t.Fatal(err)
	}
	turns[0] = externalCodexTurn("tu-ext", "Completed answer")
	turns = append(turns, externalCodexTurn("tu-later", "Later turn"))
	writeCodexHistory(t, path, turns)
	if changed, err := rt.SyncSession(opened.SessionID, cwd); err != nil || !changed {
		t.Fatalf("sync: changed=%v err=%v", changed, err)
	}
	if changed, err := rt.SyncSession(opened.SessionID, cwd); err != nil || changed {
		t.Fatalf("unchanged history was rewritten: changed=%v err=%v", changed, err)
	}
	writeCodexHistory(t, path, turns[:1])
	rt.codexSync.Delete(opened.SessionID) // simulate a restart before the external rewind is read
	if changed, err := rt.SyncSession(opened.SessionID, cwd); err != nil || !changed {
		t.Fatalf("rewind: %v %v", changed, err)
	}
	sess, _ := rt.transcripts.Load(cwd, opened.SessionID)
	saved, _ := sess.HistoryTurns()
	if len(saved) != 1 || saved[0].Messages[len(saved[0].Messages)-1].Content != "Completed answer" {
		t.Fatalf("wrong synced history: %+v", saved)
	}
}

func TestSendingInPaladinRefreshesExternalHistoryAndKeepsTheCodexThread(t *testing.T) {
	rt, _, fake := codexRuntime(t, "chat")
	cwd := t.TempDir()
	t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
	path := filepath.Join(t.TempDir(), "codex-history.json")
	t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
	turns := fakeThreadTurns("th-old")
	writeCodexHistory(t, path, turns)
	opened, err := rt.ImportCodexThread("th-old", "")
	if err != nil {
		t.Fatal(err)
	}
	turns = append(turns, externalCodexTurn("tu-outside", "Outside continuation"))
	writeCodexHistory(t, path, turns)
	info := <-submitCodex(t, rt, opened.SessionID, cwd, "continue here")
	if info.Error != "" {
		t.Fatal(info.Error)
	}
	sess, _ := rt.transcripts.Load(cwd, opened.SessionID)
	saved, _ := sess.History()
	var texts []string
	for _, m := range saved {
		texts = append(texts, m.Content)
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "Outside continuation") || strings.Index(joined, "Outside continuation") > strings.Index(joined, "continue here") {
		t.Fatal("the external continuation must precede Paladin's next turn")
	}
	log := fakeLog(t, fake)
	if strings.Contains(log, "thread/start") || !strings.Contains(log, "turn/start thread=th-old") {
		t.Fatalf("started a different Codex thread: %s", log)
	}
	// A saved local turn not flushed by Codex yet is retained, with attachments.
	if _, err := rt.SyncSession(opened.SessionID, cwd); err != nil {
		t.Fatal(err)
	}
	saved, _ = sess.History()
	count := 0
	for _, m := range saved {
		if m.Content == "continue here" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("local turn lost or duplicated: %d", count)
	}
}

func TestCodexMirrorPreservesLocalAttachmentsAndStats(t *testing.T) {
	user := transcript.UserMessage("continued in Codex")
	user.HarnessTurn = "tu-1"
	user.Attachments = []media.Attachment{{Name: "result.txt", Path: "/w/result.txt"}}
	stats := &transcript.TurnStats{DurationMs: 1234, Tokens: 50}
	local := []transcript.Turn{{Messages: []transcript.Message{user}, Stats: stats}}
	raw, _ := json.Marshal(externalCodexTurn("tu-1", "done"))
	next, _ := reconcileCodexTurns(local, []codex.Raw{codex.Decode(raw)}, nil)
	if len(next) != 1 || next[0].Stats != stats || len(next[0].Messages[0].Attachments) != 1 {
		t.Fatalf("local metadata lost: %+v", next)
	}
}

func TestCodexSyncDoesNotTouchAPaladinTurnInProgress(t *testing.T) {
	rt, log, _ := codexRuntime(t, "hang")
	cwd := t.TempDir()
	t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
	opened, err := rt.ImportCodexThread("th-old", "")
	if err != nil {
		t.Fatal(err)
	}
	done := submitCodex(t, rt, opened.SessionID, cwd, "keep working")
	log.waitFor(t, "running command", func(evs []TurnEvent) bool {
		for _, e := range evs {
			if e.Tool != nil && e.Tool.Status == "running" {
				return true
			}
		}
		return false
	})
	if changed, err := rt.SyncSession(opened.SessionID, cwd); err != nil || changed {
		t.Fatalf("synced a running turn: %v %v", changed, err)
	}
	rt.hub.StopSession(opened.SessionID, cwd)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not stop")
	}
}

func externalCodexTurn(id, answer string) map[string]any {
	return map[string]any{"id": id, "status": "completed", "startedAt": 1794900000, "items": []any{
		map[string]any{"type": "userMessage", "id": id + "-u", "content": []any{map[string]any{"type": "text", "text": "continued in Codex"}}},
		map[string]any{"type": "agentMessage", "id": id + "-a", "text": answer, "phase": "final_answer"},
	}}
}

func TestOpeningLinkedCodexSessionReadsExternalTurns(t *testing.T) {
	rt, log, _ := codexRuntime(t, "chat")
	cwd := t.TempDir()
	t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
	path := filepath.Join(t.TempDir(), "codex-history.json")
	t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
	turns := fakeThreadTurns("th-old")
	writeCodexHistory(t, path, turns)
	opened, err := rt.ImportCodexThread("th-old", "")
	if err != nil {
		t.Fatal(err)
	}
	turns = append(turns, externalCodexTurn("tu-external", "The new answer from Codex."))
	writeCodexHistory(t, path, turns)
	if _, err := rt.OpenSession(opened.SessionID, cwd); err != nil {
		t.Fatal(err)
	}
	// The continuation is read after the open returns and announced as a refresh.
	log.waitFor(t, "the reopened session to refresh", func(events []TurnEvent) bool {
		for _, e := range events {
			if e.Event == "session/refresh" && e.SessionID == opened.SessionID {
				return true
			}
		}
		return false
	})
	att, err := rt.Attach(opened.SessionID, cwd, 0)
	if err != nil {
		t.Fatal(err)
	}
	page := att.History.(session.HistoryPage)
	if len(page.Messages) == 0 || page.Messages[len(page.Messages)-1].Content != "The new answer from Codex." {
		t.Fatal("reopening the linked session did not fetch the continuation from Codex")
	}
	// Re-importing uses the same session and refreshes it too.
	turns = append(turns, externalCodexTurn("tu-external-2", "And another continuation."))
	writeCodexHistory(t, path, turns)
	again, err := rt.ImportCodexThread("th-old", "")
	if err != nil || again.SessionID != opened.SessionID {
		t.Fatalf("reimport: %+v %v", again, err)
	}
	rows, err := rt.SessionHistory(opened.SessionID, cwd)
	if err != nil || !strings.Contains(rows[len(rows)-1].Content, "another continuation") {
		t.Fatalf("reimport did not refresh: %v", err)
	}
}

// Opening a linked chat must not wait for the external client's history: the
// transcript on disk opens at once, and a change found afterwards reaches the
// UI as a session/refresh event.
func TestOpeningALinkedSessionSyncsInTheBackground(t *testing.T) {
	rt, _, _ := codexRuntime(t, "chat")
	log := newEventLog()
	rt.SetTurnSink(log.sink)
	cwd := t.TempDir()
	t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
	path := filepath.Join(t.TempDir(), "codex-history.json")
	t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
	turns := []any{externalCodexTurn("tu-ext", "First answer")}
	writeCodexHistory(t, path, turns)
	imported, err := rt.ImportCodexThread("th-old", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SyncSession(imported.SessionID, cwd); err != nil {
		t.Fatal(err)
	}
	// The external client moves on while the chat is closed.
	turns = append(turns, externalCodexTurn("tu-later", "Written while closed"))
	writeCodexHistory(t, path, turns)

	if _, err := rt.OpenSession(imported.SessionID, cwd); err != nil {
		t.Fatal(err)
	}
	log.waitFor(t, "a session/refresh once the background sync lands", func(events []TurnEvent) bool {
		for _, e := range events {
			if e.Event == "session/refresh" && e.SessionID == imported.SessionID {
				return true
			}
		}
		return false
	})
	sess, _ := rt.transcripts.Load(cwd, imported.SessionID)
	saved, _ := sess.HistoryTurns()
	if len(saved) != 2 {
		t.Fatalf("the background sync did not store the later turn: %d turns", len(saved))
	}
}

func TestOpenSessionRefreshCancelledBeforePersistence(t *testing.T) {
	for _, barrier := range []string{"undo lock", "persistence gate"} {
		for _, shutdown := range []bool{false, true} {
			stop := "runtime cancellation"
			if shutdown {
				stop = "shutdown"
			}
			t.Run(barrier+"/"+stop, func(t *testing.T) {
				rt, events, logPath := codexRuntime(t, "chat")
				id, cwd := openCodex(t, rt)
				if err := rt.transcripts.UpdateMeta(cwd, id, func(meta *transcript.Meta) error {
					meta.Harness.ThreadID = "th-old"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				history := filepath.Join(t.TempDir(), "history.json")
				t.Setenv("PALADIN_FAKE_CODEX_HISTORY", history)
				writeCodexHistory(t, history, []any{externalCodexTurn("tu-ext", "External answer")})

				// Hold a real persistence lock, then observe the worker's undo
				// reference as a barrier after both remote history reads finish.
				var unlock func()
				wantRefs := 1
				if barrier == "undo lock" {
					unlock = sync.OnceFunc(rt.undo.lock(id))
					wantRefs++ // One owner in this test, one waiting refresh.
				} else {
					gate := rt.hub.sessionGate(id)
					gate.Lock()
					unlock = sync.OnceFunc(gate.Unlock)
				}
				defer unlock()
				if _, err := rt.OpenSession(id, cwd); err != nil {
					t.Fatal(err)
				}
				rt.openSyncs.mu.Lock()
				done := rt.openSyncs.pending[id]
				rt.openSyncs.mu.Unlock()
				t.Cleanup(func() {
					rt.sideCancel()
					unlock()
					if done != nil {
						select {
						case <-done:
						case <-time.After(5 * time.Second):
							t.Error("background refresh did not finish during cleanup")
						}
					}
				})
				if done == nil {
					t.Fatal("opening a linked session did not register its refresh")
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					rt.undo.mu.Lock()
					entry := rt.undo.held[id]
					waiting := entry != nil && entry.refs == wantRefs
					rt.undo.mu.Unlock()
					if waiting {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("history refresh never reached its persistence lock")
					}
					time.Sleep(10 * time.Millisecond)
				}
				if shutdown {
					rt.ShutdownTurns(time.Second)
				} else {
					rt.sideCancel()
				}
				unlock()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("refresh did not finish after releasing its persistence lock")
				}
				sess, err := rt.transcripts.Load(cwd, id)
				if err != nil {
					t.Fatal(err)
				}
				turns, err := sess.HistoryTurns()
				if err != nil || len(turns) != 0 {
					t.Errorf("cancelled refresh persisted history after unlocking: %+v, %v", turns, err)
				}
				if _, err := os.Stat(filepath.Join(sess.Dir, codexSyncFile)); !os.IsNotExist(err) {
					t.Errorf("cancelled refresh wrote a checkpoint: %v", err)
				}
				if !rt.hub.events.flush(time.Second) {
					t.Fatal("refresh events did not finish delivery")
				}
				for _, event := range events.all() {
					if event.Event == "session/refresh" && event.SessionID == id {
						t.Error("cancelled refresh published a history change")
					}
				}
				if strings.Contains(fakeLog(t, logPath), "turn/start") {
					t.Error("reading history started a model turn")
				}
			})
		}
	}
}

func TestOpenSessionRefreshLifetime(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		name := "runtime cancellation"
		if shutdown {
			name = "shutdown"
		}
		t.Run(name, func(t *testing.T) {
			rt, events, logPath := codexRuntime(t, "history-stall")
			id, cwd := openCodex(t, rt)
			if err := rt.transcripts.UpdateMeta(cwd, id, func(meta *transcript.Meta) error {
				meta.Harness.ThreadID = "th-old"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.OpenSession(id, cwd); err != nil {
				t.Fatal(err)
			}
			rt.openSyncs.mu.Lock()
			done := rt.openSyncs.pending[id]
			rt.openSyncs.mu.Unlock()
			// Join the captured worker before this test's workspace is removed,
			// including when an assertion below fails.
			t.Cleanup(func() {
				rt.ShutdownTurns(time.Second)
				if done != nil {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("background refresh did not finish during cleanup")
					}
				}
			})
			if done == nil {
				t.Fatal("opening a linked session did not register its refresh")
			}
			deadline := time.Now().Add(5 * time.Second)
			for !strings.Contains(fakeLog(t, logPath), "history reply withheld") {
				if time.Now().After(deadline) {
					t.Fatal("background refresh never reached the blocked history request")
				}
				time.Sleep(10 * time.Millisecond)
			}
			client := rt.codex.Live()
			if client == nil {
				t.Fatal("the fake client is not live while its history reply is withheld")
			}
			select {
			case <-done:
				t.Fatal("the blocked refresh finished before runtime cancellation")
			default:
			}
			if shutdown {
				rt.ShutdownTurns(time.Second)
			} else {
				rt.sideCancel()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("runtime cancellation did not release the background history refresh")
			}
			select {
			case <-client.Done():
				if !shutdown {
					t.Fatal("cancelling a metadata read retired the shared client")
				}
			default:
				if shutdown {
					t.Fatal("shutdown did not retire the shared client")
				}
			}
			if rt.sideCtx.Err() == nil {
				t.Fatal("the runtime context was not cancelled")
			}
			sess, err := rt.transcripts.Load(cwd, id)
			if err != nil {
				t.Fatal(err)
			}
			turns, err := sess.HistoryTurns()
			if err != nil || len(turns) != 0 {
				t.Fatalf("a cancelled refresh changed local history: %+v, %v", turns, err)
			}
			if _, err := os.Stat(filepath.Join(sess.Dir, codexSyncFile)); !os.IsNotExist(err) {
				t.Fatalf("a cancelled refresh wrote a checkpoint: %v", err)
			}
			for _, event := range events.all() {
				if event.Event == "session/refresh" && event.SessionID == id {
					t.Fatal("a cancelled refresh published a history change")
				}
			}
			if strings.Contains(fakeLog(t, logPath), "turn/start") {
				t.Fatal("reading history started a model turn")
			}
		})
	}
}

// A chat opened and deleted straight away must not have its directory
// recreated or blocked by the sync that open started in the background.
func TestDeletingAJustOpenedSessionWaitsForItsBackgroundSync(t *testing.T) {
	for i := 0; i < 5; i++ {
		rt, _, _ := codexRuntime(t, "chat")
		cwd := t.TempDir()
		t.Setenv("PALADIN_FAKE_CODEX_CWD", cwd)
		path := filepath.Join(t.TempDir(), "codex-history.json")
		t.Setenv("PALADIN_FAKE_CODEX_HISTORY", path)
		turns := []any{externalCodexTurn("tu-ext", "First answer")}
		writeCodexHistory(t, path, turns)
		imported, err := rt.ImportCodexThread("th-old", "")
		if err != nil {
			t.Fatal(err)
		}
		turns = append(turns, externalCodexTurn("tu-later", "Written while closed"))
		writeCodexHistory(t, path, turns)
		if _, err := rt.OpenSession(imported.SessionID, cwd); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.DeleteSession(imported.SessionID, cwd); err != nil {
			t.Fatalf("round %d: delete right after open: %v", i, err)
		}
		time.Sleep(150 * time.Millisecond)
		if _, err := rt.transcripts.Load(cwd, imported.SessionID); err == nil {
			t.Fatalf("round %d: the session came back after it was deleted", i)
		}
	}
}
