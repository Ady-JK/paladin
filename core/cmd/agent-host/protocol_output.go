package main

import (
	"io"
	"sync"

	"github.com/Ady-JK/paladin/core/internal/jsonx"
)

// protocolOutput owns one host's JSONL serialization and queued notices.
// The caller retains ownership of the writer's lifetime.
type protocolOutput struct {
	writer io.Writer
	mu     sync.Mutex
	// State-change publishers must not wait on a slow client.
	notices *outbox
}

func newProtocolOutput(writer io.Writer) *protocolOutput {
	output := &protocolOutput{writer: writer}
	output.notices = newOutbox(output.emit)
	return output
}

func (o *protocolOutput) emit(v any) { o.emitLine(jsonx.MustMarshal(v)) }

func (o *protocolOutput) emitLine(data []byte) {
	data = append(data, '\n')
	o.mu.Lock()
	defer o.mu.Unlock()
	// Preserve best-effort delivery when the client disconnects.
	_, _ = o.writer.Write(data)
}

func (o *protocolOutput) emitResponse(response Response) { o.emitLine(encodeResponse(response)) }
