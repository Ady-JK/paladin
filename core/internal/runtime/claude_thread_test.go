package runtime

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/tools"
)

func claudeTestControl(t *testing.T, client *claude.Client, subtype string, fields map[string]any) claude.Raw {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request := map[string]any{"subtype": subtype}
	for key, value := range fields {
		request[key] = value
	}
	reply, err := client.Call(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

func awaitClaudeContinuation(t *testing.T, log *eventLog, id string) TurnInfo {
	t.Helper()
	var final TurnInfo
	log.waitFor(t, "Claude continuation completion", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.Event == "turn/done" && event.SessionID == id && event.Turn != nil && event.Turn.Resume {
				final = *event.Turn
				return true
			}
		}
		return false
	})
	return final
}

func TestClaudeIdleOutputIsAdoptedWithoutAnotherPrompt(t *testing.T) {
	rt, log := claudeRuntime(t)
	id, cwd := openClaude(t, rt)
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "hello", "full-access")); final.Error != "" {
		t.Fatal(final.Error)
	}
	client := rt.claudeThread(id).client
	claudeTestControl(t, client, "test_idle_reply", map[string]any{"text": "Autonomous follow-up"})
	final := awaitClaudeContinuation(t, log, id)
	if final.Error != "" || final.Reply != "Autonomous follow-up" || !final.Persisted {
		t.Fatalf("continuation = %+v", final)
	}
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "again", "full-access")); final.Error != "" || final.Reply != "hello world" {
		t.Fatalf("next turn = %+v", final)
	}
	rows, err := rt.SessionHistory(id, cwd)
	if err != nil || len(rows) != 5 || rows[2].Role != "assistant" || rows[2].Content != "Autonomous follow-up" {
		t.Fatalf("history = %+v, error = %v", rows, err)
	}
	if count := claudeTestControl(t, client, "test_user_prompt_count", nil).JSON("count"); count != "2" {
		t.Fatalf("user prompts = %s; expected only the two explicit messages", count)
	}
}

func TestClaudeIdleQuestionWaitsForAnAdoptedTurn(t *testing.T) {
	rt, log := claudeRuntime(t)
	id, cwd := openClaude(t, rt)
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "hello", "full-access")); final.Error != "" {
		t.Fatal(final.Error)
	}
	client := rt.claudeThread(id).client
	claudeTestControl(t, client, "test_idle_question", nil)
	log.waitFor(t, "idle Claude question", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.SessionID == id && event.Tool != nil && event.Tool.Name == "ask" && event.Tool.Status == "running" {
				return true
			}
		}
		return false
	})
	if ok, err := rt.AnswerAsk(id, "ask-1", []tools.AskAnswer{{Question: "Choose a format", Answer: "First"}}); err != nil || !ok {
		t.Fatalf("answer = %v, error = %v", ok, err)
	}
	final := awaitClaudeContinuation(t, log, id)
	if final.Error != "" || final.Reply != "First" || !final.Persisted {
		t.Fatalf("question continuation = %+v", final)
	}
	if count := claudeTestControl(t, client, "test_user_prompt_count", nil).JSON("count"); count != "1" {
		t.Fatalf("user prompts = %s; an idle question must not send a prompt", count)
	}
}

func TestClaudeCancelledQueuedAdoptionRetiresTheIdleClient(t *testing.T) {
	rt, log := claudeRuntime(t)
	if err := rt.updateSettings(func(settings *Settings) { settings.MaxConcurrentTurns = 1 }); err != nil {
		t.Fatal(err)
	}
	id, cwd := openClaude(t, rt)
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "hello", "full-access")); final.Error != "" {
		t.Fatal(final.Error)
	}
	client := rt.claudeThread(id).client
	busyID, busyCwd := openClaude(t, rt)
	busyDone := submitClaude(t, rt, busyID, busyCwd, "long-test", "full-access")
	log.waitFor(t, "other session occupying the turn slot", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.SessionID == busyID && event.Event == "chat/delta" {
				return true
			}
		}
		return false
	})
	claudeTestControl(t, client, "test_idle_question", nil)
	log.waitFor(t, "queued Claude adoption", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.SessionID == id && event.Event == "turn/queued" && event.Turn != nil && event.Turn.Resume {
				return true
			}
		}
		return false
	})
	if !rt.StopIn(id, cwd) {
		t.Fatal("stop did not cancel the queued continuation")
	}
	select {
	case <-client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled adoption left the idle client waiting for a turn")
	}
	if !rt.StopIn(busyID, busyCwd) {
		t.Fatal("stop did not find the blocking turn")
	}
	if final := awaitTurn(t, busyDone); final.Error != "" || !final.Stopped {
		t.Fatalf("blocking turn = %+v", final)
	}
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "continue", "full-access")); final.Error != "" || final.Reply != "hello world" {
		t.Fatalf("turn after cancelled adoption = %+v", final)
	}
}

func TestClosingClaudeThreadsWaitsForTheirWatchers(t *testing.T) {
	rt, _ := claudeRuntime(t)
	id, cwd := openClaude(t, rt)
	if final := awaitTurn(t, submitClaude(t, rt, id, cwd, "hello", "full-access")); final.Error != "" {
		t.Fatal(final.Error)
	}
	th := rt.claudeThread(id)
	if th == nil || th.watched == nil {
		t.Fatalf("thread %+v has no watcher to wait for", th)
	}
	rt.closeClaudeThreads()
	select {
	case <-th.watched:
	default:
		t.Fatal("closeClaudeThreads returned while the thread's watcher was still running")
	}
}

func TestAwaitClosedReportsWhetherTheChannelClosedInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if !awaitClosed(nil, time.Second) {
			t.Error("a thread with no watcher has nothing to wait for")
		}
		open := make(chan struct{})
		start := time.Now()
		if awaitClosed(open, 3*time.Second) {
			t.Error("an open channel was reported closed")
		}
		if elapsed := time.Since(start); elapsed != 3*time.Second {
			t.Errorf("waited %v, want the 3s limit", elapsed)
		}
		close(open)
		if !awaitClosed(open, time.Hour) {
			t.Error("a closed channel was reported open")
		}
		if !awaitClosed(open, 0) || !awaitClosed(open, -time.Second) {
			t.Error("a closed channel was reported open when no time was left")
		}
		if awaitClosed(make(chan struct{}), 0) {
			t.Error("an open channel was reported closed with no time left")
		}
	})
}
