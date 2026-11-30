package agent

import (
	"context"
	"fmt"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/inference"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

type observedStreamProvider struct {
	mockProvider
	ctx          context.Context
	mutateInputs bool
}

func (p *observedStreamProvider) StreamTools(ctx context.Context, system string, messages []inference.LlmMessage, defs []inference.ToolDefinition, sessionID string, tx chan<- inference.Chunk, done <-chan struct{}) error {
	p.ctx = ctx
	if p.mutateInputs {
		messages[0].Content = "changed by provider"
		if len(defs) > 0 {
			defs[0].Description = "changed by provider"
		}
	}
	return p.mockProvider.StreamTools(ctx, system, messages, defs, sessionID, tx, done)
}

func TestCompletedProviderStreamCancelsOnlyItsOwnContext(t *testing.T) {
	for _, withTools := range []bool{false, true} {
		t.Run(fmt.Sprintf("tools=%v", withTools), func(t *testing.T) {
			p := &observedStreamProvider{mockProvider: mockProvider{
				streams: []streamScript{{chunks: []inference.Chunk{inference.TextChunk("done")}}},
			}}
			sess := testSession(t, "00000000-0000-4000-8000-000000000031")
			a, _, done := newAgentForTest(t, p, sess, "hi", false, withTools)
			defer close(done)
			out, err := a.Run()
			if err != nil || out.Reply != "done" {
				t.Fatalf("turn: %+v, %v", out, err)
			}
			if p.ctx == nil || p.ctx.Err() != context.Canceled {
				t.Fatalf("completed stream context was not cancelled: %v", p.ctx)
			}
			if err := a.ctx.Err(); err != nil {
				t.Fatalf("ending a stream cancelled the whole turn: %v", err)
			}
			if p.sessionIDs[0] != sess.Meta.SessionID || p.metas[0].Kind != inference.CallAgent {
				t.Fatalf("provider lost session or call metadata: %v, %+v", p.sessionIDs, p.metas)
			}
		})
	}
}

func TestProviderStreamInputsAreIndependentOfTheTurn(t *testing.T) {
	for _, withTools := range []bool{false, true} {
		t.Run(fmt.Sprintf("tools=%v", withTools), func(t *testing.T) {
			p := &observedStreamProvider{mutateInputs: true, mockProvider: mockProvider{
				streams: []streamScript{{chunks: []inference.Chunk{inference.TextChunk("done")}}},
			}}
			sess := testSession(t, "00000000-0000-4000-8000-000000000032")
			a, _, done := newAgentForTest(t, p, sess, "hi", false, withTools)
			a.history = []transcript.Message{transcript.UserMessage("earlier")}
			defer close(done)
			if _, err := a.Run(); err != nil {
				t.Fatal(err)
			}
			if got := a.messages[0].Content; got != "earlier" {
				t.Fatalf("provider changed the turn's input: %q", got)
			}
			if withTools {
				if got := a.toolDefs[0].Description; got != "r" {
					t.Fatalf("provider changed the turn's tool definition: %q", got)
				}
			} else if p.streamDefs[0] != nil {
				t.Fatalf("plain stream received tool definitions: %+v", p.streamDefs[0])
			}
		})
	}
}
