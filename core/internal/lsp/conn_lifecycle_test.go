package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCloseJoinsConnectionWorkers(t *testing.T) {
	for _, removal := range []string{"active", "broken", "idle"} {
		for _, worker := range []string{"reader", "timed-out writer"} {
			t.Run(removal+"/"+worker, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					m := NewManager("")
					started := make(chan struct{})
					release := make(chan struct{})
					completed := make(chan struct{})
					input, output := io.Pipe()
					defer func() {
						select {
						case <-release:
						default:
							close(release)
						}
						input.Close()
						output.Close()
						m.Close()
					}()
					var c *conn
					if worker == "reader" {
						body := `{"jsonrpc":"2.0","method":"fixture/notification"}`
						frame := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
						c = newConn(strings.NewReader(frame), io.Discard, connOptions{
							onNotify: func(string, json.RawMessage) {
								close(started)
								<-release
								close(completed)
							},
						})
						<-started
					} else {
						c = newConn(input, &heldLSPWriter{started, release, completed}, connOptions{writeTimeout: time.Second})
						sent := make(chan error, 1)
						go func() { sent <- c.notify("fixture/held", nil) }()
						<-started
						// The send has already returned, but its write helper is
						// still unwinding after the owner closes the process pipes.
						if err := <-sent; err == nil || err.Error() != "language server is not reading its input" {
							t.Fatalf("stalled send returned %v", err)
						}
						input.Close()
						output.Close()
					}
					c.close()
					// Model a reaped process and completed initialization. Only
					// transport cleanup remains outstanding behind the held gate.
					s := &server{spec: Spec{ID: "fake"}, root: "workspace", cmd: &exec.Cmd{}, c: c,
						ready: make(chan struct{}), exited: make(chan struct{}), lastUse: time.Now().Add(-2 * idleAfter)}
					close(s.ready)
					close(s.exited)
					m.servers[key(s.spec.ID, s.root)] = s
					removed := make(chan struct{})
					go func() {
						defer close(removed)
						switch removal {
						case "broken":
							m.markBroken(s, errors.New("lost connection"))
						case "idle":
							m.stopIdle()
						}
					}()
					synctest.Wait()
					const closers = 3
					closed := make(chan struct{}, closers)
					for range closers {
						go func() { m.Close(); closed <- struct{}{} }()
					}
					synctest.Wait()
					if n := len(closed); n != 0 {
						t.Errorf("%d Close calls returned before the %s finished", n, worker)
					}
					close(release)
					for range closers {
						<-closed
					}
					<-removed
					select {
					case <-completed:
					default:
						t.Errorf("Close returned before worker completion")
					}
				})
			})
		}
	}
}

type heldLSPWriter struct {
	started   chan struct{}
	release   <-chan struct{}
	completed chan struct{}
}

func (w *heldLSPWriter) Write([]byte) (int, error) {
	close(w.started)
	<-w.release
	close(w.completed)
	return 0, io.ErrClosedPipe
}
