package main

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
)

type terminalWriteGate struct {
	started chan string
	release chan error
	closed  chan struct{}
}

func newTerminalWriteGate() *terminalWriteGate {
	return &terminalWriteGate{started: make(chan string), release: make(chan error), closed: make(chan struct{})}
}

func (w *terminalWriteGate) Write(data []byte) (int, error) { return w.WriteString(string(data)) }

func (w *terminalWriteGate) WriteString(data string) (int, error) {
	select {
	case w.started <- data:
	case <-w.closed:
		return 0, io.ErrClosedPipe
	}
	select {
	case err := <-w.release:
		if err != nil {
			return 0, err
		}
		return len(data), nil
	case <-w.closed:
		return 0, io.ErrClosedPipe
	}
}

func expectTerminalWrite(t *testing.T, w *terminalWriteGate, want string) {
	t.Helper()
	if got := <-w.started; got != want {
		t.Fatalf("write = %q (%d bytes), want %q (%d bytes)",
			got[:min(32, len(got))], len(got), want[:min(32, len(want))], len(want))
	}
}

func TestTerminalInputPreservesOrderAndRestartsAfterDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newTerminalWriteGate()
		defer close(writer.closed)
		input := newTerminalInput(writer)
		if err := input.send("first"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "first")
		for _, data := range []string{"second", "third"} {
			if err := input.send(data); err != nil {
				t.Fatal(err)
			}
		}
		for _, data := range []string{"second", "third"} {
			writer.release <- nil
			expectTerminalWrite(t, writer, data)
		}
		writer.release <- nil
		synctest.Wait()
		if err := input.send("after idle"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "after idle")
		writer.release <- nil
	})
}

func TestTerminalInputBoundsOnlyQueuedBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newTerminalWriteGate()
		defer close(writer.closed)
		input := newTerminalInput(writer)
		if err := input.send(strings.Repeat("x", maxQueuedInput+1)); err == nil || err.Error() != "terminal is not accepting input right now" {
			t.Fatalf("oversized input error = %v", err)
		}
		if err := input.send("in flight"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "in flight")
		queued := strings.Repeat("q", maxQueuedInput)
		if err := input.send(queued); err != nil {
			t.Fatalf("in-flight bytes counted against the queue: %v", err)
		}
		if err := input.send("overflow"); err == nil || err.Error() != "terminal is not accepting input right now" {
			t.Fatalf("queue overflow error = %v", err)
		}
		writer.release <- nil
		expectTerminalWrite(t, writer, queued)
		if err := input.send("after"); err != nil {
			t.Fatalf("dequeued bytes still counted against the queue: %v", err)
		}
		writer.release <- nil
		expectTerminalWrite(t, writer, "after")
		writer.release <- nil
	})
}

func TestTerminalInputDropsPendingWritesOnErrorAndAcceptsAnotherSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newTerminalWriteGate()
		defer close(writer.closed)
		input := newTerminalInput(writer)
		if err := input.send("failed write"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "failed write")
		for _, data := range []string{"discard one", "discard two"} {
			if err := input.send(data); err != nil {
				t.Fatal(err)
			}
		}
		writer.release <- errors.New("sink failed")
		synctest.Wait()
		if err := input.send("retry"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "retry")
		writer.release <- nil
	})
}

func TestTerminalInputQueuesAreIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newTerminalWriteGate()
		defer close(writer.closed)
		first := newTerminalInput(writer)
		if err := first.send("blocked"); err != nil {
			t.Fatal(err)
		}
		expectTerminalWrite(t, writer, "blocked")
		var output strings.Builder
		second := newTerminalInput(&output)
		if err := second.send("independent"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if output.String() != "independent" {
			t.Fatalf("another terminal's blocked input stopped delivery: %q", output.String())
		}
	})
}
