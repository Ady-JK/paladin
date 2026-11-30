package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// protocolClient exercises the public client over real HTTP. Each test owns
// only the server's post-handshake behavior, including deliberately late replies.
func protocolClient(t *testing.T, opts Options, handle func(http.ResponseWriter, wireMessage)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request wireMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch request.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "local-protocol-test")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"local-test"}}}`, request.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			handle(w, request)
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, "local-test", ServerConfig{URL: srv.URL}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestHTTPPendingRequestWakesWhenClientCloses(t *testing.T) {
	requested := make(chan struct{})
	c := protocolClient(t, Options{}, func(w http.ResponseWriter, request wireMessage) {
		if request.Method != "ping" {
			t.Errorf("unexpected method %q", request.Method)
		}
		w.WriteHeader(http.StatusAccepted) // accepted, but no RPC reply
		close(requested)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- c.Ping(ctx) }()
	select {
	case <-requested:
	case <-time.After(2 * time.Second):
		t.Fatal("ping was not sent")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("pending request after close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not release the pending request")
	}
	if err := c.Ping(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("new request after close: %v", err)
	}
}

func TestToolsChangedCallbackDoesNotBlockReply(t *testing.T) {
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c := protocolClient(t, Options{OnToolsChanged: func() {
		close(started)
		<-release
		close(finished)
	}}, func(w http.ResponseWriter, request wireMessage) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `[{"jsonrpc":"2.0","method":"notifications/tools/list_changed"},{"jsonrpc":"2.0","id":%s,"result":{}}]`, request.ID)
	})
	t.Cleanup(func() {
		close(release)
		select {
		case <-started:
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Error("tools-changed callback did not finish during cleanup")
			}
		default:
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- c.Ping(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tools-changed callback did not start")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("reply behind the notification: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked tools-changed callback held up the RPC reply")
	}
}

func TestHTTPDuplicateRepliesDoNotBlockDispatch(t *testing.T) {
	requested := make(chan string, 1)
	changed := make(chan struct{}, 1)
	c := protocolClient(t, Options{OnToolsChanged: func() { changed <- struct{}{} }},
		func(w http.ResponseWriter, request wireMessage) {
			if request.Method == "notifications/cancelled" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			requested <- idKey(request.ID)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `[{"jsonrpc":"2.0","id":%s,"result":{}},{"jsonrpc":"2.0","id":%s,"result":{}},{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}]`, request.ID, request.ID)
		})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	var pingErr error
	go func() { pingErr = c.Ping(ctx); close(done) }()
	var waiting chan response
	defer func() {
		cancel()
		if waiting != nil {
			// Release a pre-fix dispatcher blocked behind the first reply, so
			// the failing regression still joins its real HTTP request worker.
			select {
			case <-waiting:
			default:
			}
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("ping did not finish during cleanup")
		}
	}()
	select {
	case id := <-requested:
		c.mu.Lock()
		waiting = c.pending[id]
		c.mu.Unlock()
	case <-time.After(5 * time.Second):
		t.Fatal("ping did not reach the HTTP fixture")
	}
	select {
	case <-done:
		if pingErr != nil {
			t.Fatalf("ping with duplicate replies: %v", pingErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("duplicate replies blocked the HTTP response batch")
	}
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("notification after duplicate replies was not delivered")
	}
}

func TestHTTPLateCancelledReplyDoesNotSettleTheNextRequest(t *testing.T) {
	requested := make(chan json.RawMessage, 1)
	cancelled := make(chan json.RawMessage, 1)
	lateReply := make(chan json.RawMessage, 1)
	changed := make(chan struct{}, 1)
	c := protocolClient(t, Options{OnToolsChanged: func() { changed <- struct{}{} }},
		func(w http.ResponseWriter, request wireMessage) {
			switch request.Method {
			case "ping":
				requested <- request.ID
				w.WriteHeader(http.StatusAccepted)
			case "notifications/cancelled":
				cancelled <- request.Params
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: [{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}},{\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}]\n\n", <-lateReply)
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"next reply\"}]}}\n\n", request.ID)
			default:
				t.Errorf("unexpected method %q", request.Method)
			}
		})
	// Cancellation while HTTP is still sending takes a different path.
	// Observe the real transport returning so this test covers an accepted
	// request waiting for its RPC response, without relying on a sleep.
	sent := make(chan struct{})
	c.tr = &observedClientTransport{transport: c.tr, sent: sent}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- c.Ping(ctx) }()
	var id json.RawMessage
	select {
	case id = <-requested:
	case <-time.After(2 * time.Second):
		t.Fatal("ping was not sent")
	}
	lateReply <- id
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("the accepted request did not finish sending")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled request did not return")
	}
	select {
	case raw := <-cancelled:
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
			Reason    string          `json:"reason"`
		}
		if err := json.Unmarshal(raw, &params); err != nil || string(params.RequestID) != string(id) || params.Reason != "cancelled" {
			t.Fatalf("cancellation params: %s, %v", raw, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation notification was not sent")
	}
	next, cancelNext := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelNext()
	reply, err := c.CallTool(next, "echo", json.RawMessage(`{}`))
	if err != nil || reply.Text() != "next reply" {
		t.Fatalf("request after a late reply: %+v, %v", reply, err)
	}
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("the intervening notification was not delivered")
	}
}

func TestHTTPCancelDuringSendDoesNotSendAnRPCCancellation(t *testing.T) {
	requested := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	cancelled := make(chan struct{}, 1)
	c := protocolClient(t, Options{}, func(w http.ResponseWriter, request wireMessage) {
		switch request.Method {
		case "ping":
			close(requested)
			<-release // keep HTTP blocked until the cancelled client returns
		case "notifications/cancelled":
			cancelled <- struct{}{}
		default:
			t.Errorf("unexpected method %q", request.Method)
		}
		w.WriteHeader(http.StatusAccepted)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- c.Ping(ctx) }()
	select {
	case <-requested:
	case <-time.After(2 * time.Second):
		t.Fatal("ping was not sent")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled HTTP send: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled HTTP send did not return")
	}
	select {
	case <-cancelled:
		t.Fatal("a send cancelled before HTTP completed sent an RPC cancellation")
	default:
	}
	if err := c.Err(); err != nil {
		t.Fatalf("cancelling a send retired the client: %v", err)
	}
}

type observedClientTransport struct {
	transport
	sent chan struct{}
}

func (t *observedClientTransport) send(ctx context.Context, msg []byte) error {
	err := t.transport.send(ctx, msg)
	var request wireMessage
	if err == nil && json.Unmarshal(msg, &request) == nil && request.Method == "ping" {
		close(t.sent)
	}
	return err
}
