package runtime

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestCodexCommandRepairStopsWithRuntimeCancellation(t *testing.T) {
	rt, events, logPath := codexRuntime(t, "history-stall")
	id, cwd := openCodex(t, rt)
	if err := rt.transcripts.UpdateMeta(cwd, id, func(meta *transcript.Meta) error {
		meta.Harness.ThreadID = "th-repair"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sess, err := rt.transcripts.Load(cwd, id)
	if err != nil {
		t.Fatal(err)
	}
	callID, name := "exec-old", "shell"
	if err := sess.AppendTurn([]transcript.Message{
		transcript.UserMessage("saved request"),
		{Role: transcript.RoleAssistant, ToolCalls: &[]transcript.ToolCall{{ID: callID, Name: name, Arguments: `{"command":"sleep 1"}`}}},
		{Role: transcript.RoleTool, ToolCallID: &callID, Name: &name, Content: `{"status":"running","output":"waiting"}`},
	}); err != nil {
		t.Fatal(err)
	}
	before, err := sess.HistoryTurns()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.repairCodexSession(cwd, id, "th-repair")
	}()
	// Cleanup closes the client even if cancellation propagation regresses,
	// then joins the worker before temporary history/log files are removed.
	t.Cleanup(func() {
		rt.ShutdownTurns(time.Second)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("command repair did not finish during cleanup")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(fakeLog(t, logPath), "history reply withheld") {
		if time.Now().After(deadline) {
			t.Fatal("repair did not reach the blocked history request")
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := rt.codex.Live()
	if client == nil {
		t.Fatal("the fake client is not live while repair is waiting")
	}
	select {
	case <-done:
		t.Fatal("repair finished before runtime cancellation")
	default:
	}
	rt.sideCancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runtime cancellation did not release the command repair read")
	}
	select {
	case <-client.Done():
		t.Fatal("cancelling command repair retired the shared client")
	default:
	}
	after, err := sess.HistoryTurns()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("cancelled repair changed saved history: before=%+v after=%+v error=%v", before, after, err)
	}
	for _, event := range events.all() {
		if event.Event == "session/refresh" && event.SessionID == id {
			t.Fatal("cancelled repair published a history change")
		}
	}
	if strings.Contains(fakeLog(t, logPath), "turn/start") {
		t.Fatal("repair started a model turn")
	}
}
