package mcp

import (
	"testing"
	"testing/synctest"
)

func TestDuplicateReplyDoesNotBlockNextMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pending := make(chan response, 1)
		logs := make(chan string, 1)
		c := &Client{pending: map[string]chan response{"7": pending}, done: make(chan struct{}),
			stderr: newTail(1024), opts: Options{OnLog: func(line string) { logs <- line }}}
		c.dispatch([]byte(`{"jsonrpc":"2.0","id":7,"result":{"value":"first"}}`))
		dispatched := make(chan struct{})
		go func() {
			c.dispatch([]byte(`{"jsonrpc":"2.0","id":"7","result":{"value":"duplicate"}}`))
			c.dispatch([]byte(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"after duplicate"}}`))
			close(dispatched)
		}()
		synctest.Wait()
		select {
		case <-dispatched:
		default:
			t.Error("duplicate reply blocked later message delivery")
		}
		if len(logs) != 1 {
			t.Error("the notification after a duplicate was not delivered before the caller drained its reply")
		}
		// Drain and join even on failure so a regression cannot strand the worker.
		first := <-pending
		<-dispatched
		if string(first.result) != `{"value":"first"}` {
			t.Fatalf("first reply was replaced: %s", first.result)
		}
		select {
		case duplicate := <-pending:
			t.Fatalf("duplicate reply was queued: %s", duplicate.result)
		default:
		}
	})
}
