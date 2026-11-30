package runtime

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestCodexEventProjectionPreservesMessageBoundaries(t *testing.T) {
	var chunks []agent.ChatChunk
	run := &codexRun{sessionID: "owner", emit: func(chunk agent.ChatChunk) { chunks = append(chunks, chunk) },
		streamed: map[string]int{}, summary: map[string]int64{}, tools: map[string]*codexTool{}}
	events := []struct{ method, params string }{
		{"turn/started", `{"turn":{"id":"current"}}`},
		{"item/reasoning/summaryTextDelta", `{"itemId":"r1","summaryIndex":0,"delta":"Consider."}`},
		{"item/reasoning/summaryTextDelta", `{"itemId":"r1","summaryIndex":1,"delta":"Act."}`},
		{"item/agentMessage/delta", `{"itemId":"m1","delta":"First"}`},
		{"item/completed", `{"item":{"type":"agentMessage","id":"m1","text":"First answer."}}`},
		{"item/completed", `{"item":{"type":"agentMessage","id":"m1","text":"First answer."}}`},
		{"item/completed", `{"item":{"type":"agentMessage","id":"m2","text":"Second answer."}}`},
		{"item/started", `{"item":{"type":"commandExecution","id":"cmd","command":"echo streamed","cwd":"/w","status":"inProgress"}}`},
		{"item/commandExecution/outputDelta", `{"itemId":"cmd","delta":"streamed\n"}`},
		{"item/completed", `{"item":{"type":"commandExecution","id":"cmd","status":"completed","exitCode":0}}`},
		{"item/completed", `{"item":{"type":"agentMessage","id":"m3","text":"Done."}}`},
		{"turn/completed", `{"turn":{"id":"previous","status":"failed","error":{"message":"late failure"}}}`},
		{"turn/completed", `{"turn":{"id":"current","status":"completed"}}`},
	}
	for i, event := range events {
		done, err := run.handle(codex.Inbound{Method: event.method, Params: json.RawMessage(event.params)})
		if err != nil || done != (i == len(events)-1) {
			t.Fatalf("event %d (%s): done=%v err=%v", i, event.method, done, err)
		}
	}
	run.closeOpenTools()
	run.flushText(nil)

	var text, reasoning strings.Builder
	var tools []string
	for _, chunk := range chunks {
		if chunk.SessionID != "owner" {
			t.Fatalf("event lost its session: %+v", chunk)
		}
		text.WriteString(chunk.Delta)
		reasoning.WriteString(chunk.Reasoning)
		if chunk.Tool != nil {
			tools = append(tools, chunk.Tool.ID+":"+chunk.Tool.Status)
		}
	}
	if text.String() != "First answer.\n\nSecond answer.Done." || run.reply.String() != text.String() {
		t.Fatalf("completed messages duplicated or lost text: live=%q reply=%q", text.String(), run.reply.String())
	}
	if reasoning.String() != "Consider.\n\nAct." || strings.Join(tools, ",") != "cmd:running,cmd:ok" {
		t.Fatalf("reasoning/card boundaries changed: reasoning=%q tools=%v", reasoning.String(), tools)
	}

	// Saved items carry full text and output, while live events can carry only
	// deltas. Both paths must keep the same transcript boundaries and contents.
	saved := codex.Decode([]byte(`{"status":"completed","items":[
		{"type":"reasoning","id":"r1","summary":["Consider.","Act."]},
		{"type":"agentMessage","id":"m1","text":"First answer."},
		{"type":"agentMessage","id":"m2","text":"Second answer."},
		{"type":"commandExecution","id":"cmd","command":"echo streamed","cwd":"/w","status":"completed","exitCode":0,"aggregatedOutput":"streamed\n"},
		{"type":"agentMessage","id":"m3","text":"Done."}
	]}`))
	id, name := "cmd", "shell"
	calls := []transcript.ToolCall{{ID: id, Name: name, Arguments: `{"command":"echo streamed","cwd":"/w"}`}}
	want := []transcript.Message{
		{Role: transcript.RoleAssistant, Content: "First answer.\n\nSecond answer.", Reasoning: "Consider.\n\nAct.", ToolCalls: &calls},
		{Role: transcript.RoleTool, Content: `{"exit_code":0,"output":"streamed\n","status":"completed"}`, ToolCallID: &id, Name: &name},
		{Role: transcript.RoleAssistant, Content: "Done."},
	}
	for source, rows := range map[string][]transcript.Message{"live": run.records, "saved": codexTurnMessages(saved)} {
		for i := range rows {
			rows[i].CreatedAt = time.Time{}
		}
		if !reflect.DeepEqual(rows, want) {
			t.Fatalf("%s transcript changed:\ngot  %+v\nwant %+v", source, rows, want)
		}
	}
}

func TestCodexHistoryProjectionRetainsLargeToolSequences(t *testing.T) {
	// Hundreds of commands exercise sustained replay; a short fixture can hide
	// blocked event delivery. The bubble detects it without a wall-clock wait.
	synctest.Test(t, func(t *testing.T) {
		const count = 400
		items := []any{map[string]any{"type": "userMessage", "content": []any{
			map[string]any{"type": "text", "text": "saved request"},
		}}}
		for i := range count {
			items = append(items, map[string]any{
				"type": "commandExecution", "id": fmt.Sprintf("cmd-%d", i),
				"command": fmt.Sprintf("echo result-%03d", i), "aggregatedOutput": fmt.Sprintf("result-%03d", i),
				"status": "completed", "exitCode": 0,
			})
		}
		data, err := json.Marshal(map[string]any{"id": "large-history", "status": "completed", "items": items})
		if err != nil {
			t.Fatal(err)
		}
		rows := codexTurnMessages(codex.Decode(data))
		if len(rows) == 0 || rows[0].Role != transcript.RoleUser || rows[0].Content != "saved request" {
			t.Fatalf("saved user message changed: %+v", rows)
		}
		seen := 0
		for _, row := range rows {
			if row.Role != transcript.RoleTool {
				continue
			}
			var result struct {
				Output string `json:"output"`
			}
			if err := json.Unmarshal([]byte(row.Content), &result); err != nil || row.IsError || result.Output != fmt.Sprintf("result-%03d", seen) {
				t.Fatalf("tool result %d changed: %+v", seen, row)
			}
			seen++
		}
		if seen != count {
			t.Fatalf("saved tool results = %d, want %d", seen, count)
		}
	})
}

func TestCodexLiveEventsKeepSessionAndBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx := make(chan agent.ChatChunk)
		run := &codexRun{sessionID: "owner", emit: func(chunk agent.ChatChunk) { tx <- chunk }}
		finished := make(chan struct{})
		go func() {
			run.send(agent.ChatChunk{SessionID: "other", Delta: "hello"})
			close(finished)
		}()
		synctest.Wait()
		select {
		case <-finished:
			t.Fatal("live delivery bypassed channel backpressure")
		default:
		}
		chunk := <-tx
		if chunk.SessionID != "owner" || chunk.Delta != "hello" {
			t.Fatalf("live chunk changed: %+v", chunk)
		}
		synctest.Wait()
		select {
		case <-finished:
		default:
			t.Fatal("live delivery did not complete after receiving its chunk")
		}
	})
}
