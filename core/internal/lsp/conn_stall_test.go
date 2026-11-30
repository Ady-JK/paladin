package lsp

import (
	"bufio"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

// A server that stops reading its input must not hold every edit behind a
// blocked write: the write gives up, the connection is retired and the
// owner is told so it can kill the process.
func TestSendToAServerThatStoppedReadingGivesUp(t *testing.T) {
	r, w := io.Pipe() // nobody reads w's other end
	defer r.Close()
	defer w.Close()
	out, outW := io.Pipe() // a server that stays quiet but alive
	defer out.Close()
	defer outW.Close()
	stalled := make(chan struct{})
	c := newConn(out, w, connOptions{writeTimeout: 200 * time.Millisecond, onStall: func() { close(stalled) }})
	start := time.Now()
	err := c.send(message{Method: "textDocument/didChange", Params: []byte(`{}`)})
	if err == nil || err.Error() != "language server is not reading its input" || time.Since(start) > 3*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
	select {
	case <-stalled:
	case <-time.After(time.Second):
		t.Fatal("the owner was not told")
	}
	select {
	case <-c.closed:
	default:
		t.Fatal("the connection stayed open")
	}
}

// A test connection with a short timeout must not shorten the lifetime of
// another server's blocked write. Its owner can still unblock it normally.
func TestConnectionWriteTimeoutsAreIndependent(t *testing.T) {
	fromServer, serverOutput := io.Pipe()
	defer fromServer.Close()
	defer serverOutput.Close()
	toServer, clientOutput := io.Pipe()
	defer toServer.Close()
	defer clientOutput.Close()
	started := make(chan struct{})
	writer := &observedLSPWriter{Writer: clientOutput, started: started}
	slow := newConn(fromServer, writer, connOptions{})
	defer slow.close()
	result := make(chan error, 1)
	go func() { result <- slow.send(message{Method: "slow"}) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the first connection did not begin writing")
	}

	quiet, quietOutput := io.Pipe()
	defer quiet.Close()
	defer quietOutput.Close()
	blocked, blockedOutput := io.Pipe()
	defer blocked.Close()
	defer blockedOutput.Close()
	fast := newConn(quiet, blockedOutput, connOptions{writeTimeout: 50 * time.Millisecond})
	defer fast.close()
	if err := fast.send(message{Method: "fast"}); err == nil {
		t.Fatal("the short-timeout connection did not report a stalled write")
	}
	select {
	case <-slow.closed:
		t.Fatal("another connection's timeout retired the first one")
	default:
	}
	read := make(chan error, 1)
	go func() { _, err := readFrame(bufio.NewReader(toServer)); read <- err }()
	for _, done := range []<-chan error{read, result} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("the first connection did not finish its write: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the first connection stayed blocked after its server resumed reading")
		}
	}
}

// The reader starts in the constructor. A server can ask for a response
// immediately, before the caller has had a chance to configure anything else.
func TestServerRequestHasStallHandlerFromConstruction(t *testing.T) {
	fromServer, serverOutput := io.Pipe()
	defer fromServer.Close()
	defer serverOutput.Close()
	blocked, clientOutput := io.Pipe()
	defer blocked.Close()
	defer clientOutput.Close()
	stalled := make(chan struct{})
	c := newConn(fromServer, clientOutput, connOptions{
		writeTimeout: 50 * time.Millisecond,
		onStall:      func() { close(stalled) },
	})
	defer c.close()
	body := `{"jsonrpc":"2.0","id":1,"method":"workspace/configuration"}`
	if _, err := fmt.Fprintf(serverOutput, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stalled:
	case <-time.After(2 * time.Second):
		t.Fatal("the constructor's stall handler did not run for a server request")
	}
}

// observedLSPWriter lets a test wait until a write really starts, rather
// than relying on a sleep to arrange two concurrent connections.
type observedLSPWriter struct {
	io.Writer
	started chan struct{}
	once    sync.Once
}

func (w *observedLSPWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	return w.Writer.Write(p)
}
