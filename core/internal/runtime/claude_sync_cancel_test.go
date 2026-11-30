package runtime

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestClaudeOpenRefreshCancelledBeforePersistence(t *testing.T) {
	for _, checkpointExists := range []bool{false, true} {
		for _, shutdown := range []bool{false, true} {
			name, stop := "new checkpoint", "runtime cancellation"
			if checkpointExists {
				name = "saved checkpoint"
			}
			if shutdown {
				stop = "shutdown"
			}
			t.Run(name+"/"+stop, func(t *testing.T) {
				rt, sess, file := linkedClaudeSyncFixture(t)
				if checkpointExists {
					if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || !changed {
						t.Fatalf("initial refresh = %v, %v", changed, err)
					}
					writeClaudeSyncHistory(t, file, sess.Meta.Cwd, "Later external answer")
				}
				before, err := sess.HistoryTurns()
				if err != nil {
					t.Fatal(err)
				}
				checkpoint := filepath.Join(sess.Dir, "claude-sync.json")
				beforeCheckpoint, err := os.ReadFile(checkpoint)
				if checkpointExists && err != nil || !checkpointExists && !os.IsNotExist(err) {
					t.Fatalf("initial checkpoint: %v", err)
				}
				events := newEventLog()
				rt.SetTurnSink(events.sink)
				// No transcript write can begin until cancellation has happened,
				// even if the worker finishes reading the external file first.
				gate := rt.hub.sessionGate(sess.Meta.SessionID)
				gate.Lock()
				unlock := sync.OnceFunc(gate.Unlock)
				defer unlock()
				if _, err := rt.OpenSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil {
					t.Fatal(err)
				}
				rt.openSyncs.mu.Lock()
				done := rt.openSyncs.pending[sess.Meta.SessionID]
				rt.openSyncs.mu.Unlock()
				t.Cleanup(func() {
					rt.sideCancel()
					unlock()
					if done != nil {
						select {
						case <-done:
						case <-time.After(5 * time.Second):
							t.Error("Claude refresh did not finish during cleanup")
						}
					}
					rt.ShutdownTurns(time.Second)
					if rt.sessionIndex != nil {
						if err := rt.sessionIndex.Close(); err != nil {
							t.Error(err)
						}
					}
				})
				if done == nil {
					t.Fatal("opening the linked session did not register a refresh")
				}
				if shutdown {
					rt.ShutdownTurns(time.Second)
				} else {
					rt.sideCancel()
				}
				unlock()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("Claude refresh did not finish after releasing the gate")
				}
				after, err := sess.HistoryTurns()
				if err != nil || !reflect.DeepEqual(after, before) {
					t.Errorf("cancelled refresh changed local history: %+v, %v", after, err)
				}
				afterCheckpoint, err := os.ReadFile(checkpoint)
				if checkpointExists {
					if err != nil || !bytes.Equal(afterCheckpoint, beforeCheckpoint) {
						t.Errorf("cancelled refresh changed the saved checkpoint: %x, %v", afterCheckpoint, err)
					}
				} else if !os.IsNotExist(err) {
					t.Errorf("cancelled refresh created a checkpoint: %v", err)
				}
				if !rt.hub.events.flush(time.Second) {
					t.Fatal("refresh events did not finish delivery")
				}
				for _, event := range events.all() {
					if event.Event == "session/refresh" && event.SessionID == sess.Meta.SessionID {
						t.Error("cancelled refresh published a history change")
					}
				}
			})
		}
	}
}

func TestOpeningClaudeSessionAfterCancellationKeepsCachedHistoryWithoutSchedulingRefresh(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		name := "runtime cancellation"
		if shutdown {
			name = "shutdown"
		}
		t.Run(name, func(t *testing.T) {
			rt, sess, file := linkedClaudeSyncFixture(t)
			if changed, err := rt.SyncSession(sess.Meta.SessionID, sess.Meta.Cwd); err != nil || !changed {
				t.Fatalf("initial refresh = %v, %v", changed, err)
			}
			before, err := sess.HistoryTurns()
			if err != nil {
				t.Fatal(err)
			}
			writeClaudeSyncHistory(t, file, sess.Meta.Cwd, "External answer after cancellation")
			// If a late worker is admitted, it cannot finish and disappear
			// before we inspect admission: persistence is held until then.
			gate := rt.hub.sessionGate(sess.Meta.SessionID)
			gate.Lock()
			unlock := sync.OnceFunc(gate.Unlock)
			defer unlock()
			if shutdown {
				rt.ShutdownTurns(time.Second)
			} else {
				rt.sideCancel()
			}
			opened, err := rt.OpenSession(sess.Meta.SessionID, sess.Meta.Cwd)
			if err != nil || opened.SessionID != sess.Meta.SessionID || opened.Cwd != sess.Meta.Cwd || opened.Harness != HarnessClaude {
				t.Fatalf("opening cached history changed: %+v, %v", opened, err)
			}
			rt.openSyncs.mu.Lock()
			done := rt.openSyncs.pending[sess.Meta.SessionID]
			rt.openSyncs.mu.Unlock()
			t.Cleanup(func() {
				unlock()
				if done != nil {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("late Claude refresh did not finish during cleanup")
					}
				}
				rt.ShutdownTurns(time.Second)
				if rt.sessionIndex != nil {
					if err := rt.sessionIndex.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			if done != nil {
				t.Error("cancelled runtime admitted a new history refresh")
			}
			after, err := sess.HistoryTurns()
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Errorf("opening after cancellation changed cached history: %+v, %v", after, err)
			}
		})
	}
}
