package runtime

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/tools"
)

func TestCodexQuestionCanBeResolvedWhenPublished(t *testing.T) {
	for _, dismiss := range []bool{false, true} {
		t.Run(fmt.Sprintf("dismiss=%v", dismiss), func(t *testing.T) {
			rt, _ := testRuntime(t)
			t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var responseErr error
			var states []string
			run := &codexRun{r: rt, sessionID: "owner", ctx: ctx, tools: map[string]*codexTool{}}
			run.emit = func(chunk agent.ChatChunk) {
				if chunk.Tool == nil {
					return
				}
				states = append(states, chunk.Tool.Status)
				if chunk.Tool.Status != "running" {
					return
				}
				// Reply synchronously at publication, before the sender can
				// advance. A sleep or polling the registry would hide the gap.
				if dismiss {
					if !rt.CancelAsk(chunk.SessionID, chunk.Tool.ID) {
						responseErr = errors.New("published question could not be dismissed")
					}
				} else if ok, err := rt.AnswerAsk(chunk.SessionID, chunk.Tool.ID, []tools.AskAnswer{{Answer: "B"}}); err != nil || !ok {
					responseErr = fmt.Errorf("published question could not be answered: ok=%v err=%v", ok, err)
				}
				if responseErr != nil {
					cancel() // Let the old implementation finish after the failed reply.
				}
			}
			answers, err := run.ask("question", []tools.AskQuestion{{Question: "Pick one", Options: []string{"A", "B"}}})
			if responseErr != nil {
				t.Fatal(responseErr)
			}
			wantStates := "running,ok"
			if dismiss {
				wantStates = "running,failed"
				if err == nil || !strings.Contains(err.Error(), "cancelled by the user") {
					t.Fatalf("dismissal result: answers=%v err=%v", answers, err)
				}
			} else if err != nil || !reflect.DeepEqual(answers, []tools.AskAnswer{{Question: "Pick one", Answer: "B"}}) {
				t.Fatalf("answer result: answers=%v err=%v", answers, err)
			}
			if strings.Join(states, ",") != wantStates || rt.ask.Pending("owner", "question") || len(run.tools) != 0 {
				t.Fatalf("question did not settle: states=%v pending=%v tools=%v", states, rt.ask.Pending("owner", "question"), run.tools)
			}
		})
	}
}
