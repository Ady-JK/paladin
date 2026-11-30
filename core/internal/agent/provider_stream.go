package agent

import (
	"context"

	"github.com/Ady-JK/paladin/core/internal/inference"
)

// providerStream belongs to one model round. The worker publishes one result
// before closing chunks. Buffering the result lets it finish even when a plain
// round returns early; the caller owns cancellation and decides when to wait.
type providerStream struct {
	chunks <-chan inference.Chunk
	result <-chan error
	cancel context.CancelFunc
}

func (a *Agent) startProviderStream(defs []inference.ToolDefinition) providerStream {
	chunks := make(chan inference.Chunk, 64)
	result := make(chan error, 1)
	ctx, cancel := context.WithCancel(a.ctx)
	go a.startToolStream(a.callContext(ctx, inference.CallAgent), chunks, result,
		append([]inference.LlmMessage(nil), a.messages...),
		append([]inference.ToolDefinition(nil), defs...), a.session.Meta.SessionID)
	return providerStream{chunks: chunks, result: result, cancel: cancel}
}

func (a *Agent) startToolStream(ctx context.Context, chunks chan inference.Chunk, result chan<- error, messages []inference.LlmMessage, tools []inference.ToolDefinition, sessionID string) {
	defer close(chunks)
	result <- guardProvider(func() error {
		return a.TimeGen(func() error {
			return a.provider.StreamTools(ctx, a.system, messages, tools, sessionID, chunks, a.done)
		})
	})
}
