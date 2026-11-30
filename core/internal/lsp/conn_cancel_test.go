package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestCancellationDuringWritePreservesFrameCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		input, serverOutput := io.Pipe()
		serverInput, output := io.Pipe()
		started := make(chan struct{})
		c := newConn(input, &observedLSPWriter{Writer: output, started: started}, connOptions{})
		var workers sync.WaitGroup
		defer func() {
			c.close()
			input.Close()
			serverOutput.Close()
			serverInput.Close()
			output.Close()
			workers.Wait()
		}()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		workers.Add(1)
		go func() {
			defer workers.Done()
			result <- c.call(ctx, "active", nil, nil)
		}()
		<-started
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("active frame was abandoned before write completion: %v", err)
		default:
		}
		read := make(chan error, 1)
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, err := readFrame(bufio.NewReader(serverInput))
			read <- err
		}()
		if err := <-read; err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("completed frame returned %v", err)
		}
		select {
		case <-c.closed:
			t.Fatal("completed frame cancellation retired the connection")
		default:
		}
	})
}

func TestInterruptedCallDoesNotWriteAFrame(t *testing.T) {
	for _, mode := range []string{"cancelled", "expired"} {
		t.Run(mode, func(t *testing.T) {
			input, serverOutput := io.Pipe()
			defer input.Close()
			defer serverOutput.Close()
			var output bytes.Buffer
			c := newConn(input, &output, connOptions{})
			defer c.close()
			var ctx context.Context
			var cancel context.CancelFunc
			if mode == "expired" {
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			} else {
				ctx, cancel = context.WithCancel(context.Background())
				cancel()
			}
			defer cancel()
			if err := c.call(ctx, "interrupted", nil, nil); !errors.Is(err, ctx.Err()) {
				t.Fatalf("got %v want %v", err, ctx.Err())
			}
			if output.Len() != 0 {
				t.Fatalf("interrupted call wrote %d bytes", output.Len())
			}
			c.mu.Lock()
			pending := len(c.pending)
			c.mu.Unlock()
			if pending != 0 {
				t.Fatalf("interrupted call left %d pending entries", pending)
			}
			c.close()
			if err := c.call(ctx, "closed", nil, nil); !errors.Is(err, errClosed) {
				t.Fatalf("closed connection changed error precedence: %v", err)
			}
			var invalid *json.UnsupportedTypeError
			if err := c.call(ctx, "invalid", make(chan struct{}), nil); !errors.As(err, &invalid) {
				t.Fatalf("parameter encoding changed error precedence: %v", err)
			}
		})
	}
}

func TestQueuedCallCancellationDoesNotWaitForOrRetireTheWriter(t *testing.T) {
	input, serverOutput := io.Pipe()
	serverInput, output := io.Pipe()
	started := make(chan struct{})
	stalled := make(chan struct{})
	c := newConn(input, &observedLSPWriter{Writer: output, started: started}, connOptions{
		onStall: func() { close(stalled) },
	})
	var workers sync.WaitGroup
	defer func() {
		c.close()
		input.Close()
		serverOutput.Close()
		serverInput.Close()
		output.Close()
		workers.Wait()
	}()
	held := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		held <- c.send(message{Method: "held"})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first write did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queued := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		queued <- c.call(ctx, "cancelled", nil, nil)
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		pending := len(c.pending)
		c.mu.Unlock()
		if pending == 1 {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("queued call did not register")
		case <-tick.C:
		}
	}
	cancel()
	select {
	case err := <-queued:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued call got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled call stayed queued behind the active writer")
	}
	c.mu.Lock()
	pending := len(c.pending)
	c.mu.Unlock()
	if pending != 0 {
		t.Fatalf("cancelled call left %d pending entries", pending)
	}
	select {
	case <-c.closed:
		t.Fatal("queued cancellation retired the connection")
	case <-stalled:
		t.Fatal("queued cancellation invoked the stall handler")
	default:
	}
	// Resume the peer. It must see only the active frame and the fresh call;
	// the cancelled request must never reach the stream.
	peer := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		r := bufio.NewReader(serverInput)
		for _, method := range []string{"held", "after"} {
			body, err := readFrame(r)
			if err != nil {
				peer <- err
				return
			}
			var m message
			if err := json.Unmarshal(body, &m); err != nil {
				peer <- err
				return
			}
			if m.Method != method {
				peer <- fmt.Errorf("got frame %q want %q", m.Method, method)
				return
			}
			if len(m.ID) != 0 {
				reply, err := json.Marshal(message{JSONRPC: "2.0", ID: m.ID, Result: json.RawMessage(`"ok"`)})
				if err != nil {
					peer <- err
					return
				}
				if _, err := fmt.Fprintf(serverOutput, "Content-Length: %d\r\n\r\n%s", len(reply), reply); err != nil {
					peer <- err
					return
				}
			}
		}
		peer <- nil
	}()
	if err := <-held; err != nil {
		t.Fatalf("active write changed: %v", err)
	}
	after, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	var result string
	if err := c.call(after, "after", nil, &result); err != nil || result != "ok" {
		t.Fatalf("connection could not be reused: result=%q err=%v", result, err)
	}
	if err := <-peer; err != nil {
		t.Fatal(err)
	}
}
