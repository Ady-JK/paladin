package main

import (
	"errors"
	"io"
	"sync"
)

// maxQueuedInput bounds what a terminal that is not reading can hold.
const maxQueuedInput = 1 << 20

// terminalInput owns one terminal's pending input and on-demand writer worker.
// A PTY write can block once the shell's buffer fills; RPC callers must not.
// The process reader owns closing the PTY, which releases a blocked write.
type terminalInput struct {
	writer      io.Writer
	mu          sync.Mutex
	queue       []string
	queuedBytes int
	draining    bool
}

func newTerminalInput(writer io.Writer) *terminalInput { return &terminalInput{writer: writer} }

// send queues data for the terminal and returns at once.
func (e *terminalInput) send(data string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.queuedBytes+len(data) > maxQueuedInput {
		return errors.New("terminal is not accepting input right now")
	}
	e.queue = append(e.queue, data)
	e.queuedBytes += len(data)
	if !e.draining {
		e.draining = true
		go e.drain()
	}
	return nil
}

func (e *terminalInput) drain() {
	for {
		e.mu.Lock()
		if len(e.queue) == 0 {
			e.draining = false
			e.mu.Unlock()
			return
		}
		data := e.queue[0]
		e.queue = e.queue[1:]
		e.queuedBytes -= len(data)
		e.mu.Unlock()
		if _, err := io.WriteString(e.writer, data); err != nil {
			e.mu.Lock()
			e.queue, e.queuedBytes, e.draining = nil, 0, false
			e.mu.Unlock()
			return
		}
	}
}
