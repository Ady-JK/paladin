package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"testing"
	"time"
)

// protocolPeer exercises the real client over pipes without spawning Codex or
// using the developer's account. Closing both directions joins the read loop.
type protocolPeer struct {
	client   *Client
	requests *json.Decoder
	events   *json.Encoder
}

func newProtocolPeer(t *testing.T) protocolPeer {
	t.Helper()
	requests, stdin := io.Pipe()
	stdout, events := io.Pipe()
	c := newClient(&exec.Cmd{}, stdin, &tail{max: 256})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		c.read(stdout)
	}()
	t.Cleanup(func() {
		c.Close()
		_ = events.Close()
		_ = stdout.Close()
		_ = requests.Close()
		select {
		case <-readDone:
		case <-time.After(3 * time.Second):
			t.Error("client stdout reader did not stop")
		}
	})
	return protocolPeer{client: c, requests: json.NewDecoder(requests), events: json.NewEncoder(events)}
}

func (p protocolPeer) request(t *testing.T) wireMessage {
	t.Helper()
	type decoded struct {
		message wireMessage
		err     error
	}
	done := make(chan decoded, 1)
	go func() {
		var m wireMessage
		err := p.requests.Decode(&m)
		done <- decoded{message: m, err: err}
	}()
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result.message
	case <-time.After(3 * time.Second):
		t.Fatal("client did not send a request")
		return wireMessage{}
	}
}

func (p protocolPeer) send(t *testing.T, message wireMessage) {
	t.Helper()
	if err := p.events.Encode(message); err != nil {
		t.Fatal(err)
	}
}

func awaitCall(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("client call did not finish")
		return nil
	}
}

func TestClientMatchesOutOfOrderReplies(t *testing.T) {
	p := newProtocolPeer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type answer struct {
		Value string `json:"value"`
	}
	first, second := answer{}, answer{}
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { firstDone <- p.client.Call(ctx, "first", map[string]string{"input": "one"}, &first) }()
	request1 := p.request(t)
	go func() { secondDone <- p.client.Call(ctx, "second", nil, &second) }()
	request2 := p.request(t)
	if request1.Method != "first" || request2.Method != "second" || string(request1.ID) == string(request2.ID) {
		t.Fatalf("unexpected requests: %+v, %+v", request1, request2)
	}
	p.send(t, wireMessage{ID: request2.ID, Result: json.RawMessage(`{"value":"two"}`)})
	if err := awaitCall(t, secondDone); err != nil || second.Value != "two" {
		t.Fatalf("second reply = %+v, %v", second, err)
	}
	p.send(t, wireMessage{ID: request1.ID, Result: json.RawMessage(`{"value":"one"}`)})
	if err := awaitCall(t, firstDone); err != nil || first.Value != "one" {
		t.Fatalf("first reply = %+v, %v", first, err)
	}
}

func TestClientCancellationIgnoresLateReplies(t *testing.T) {
	p := newProtocolPeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.client.Call(ctx, "cancelled", nil, nil) }()
	request := p.request(t)
	cancel()
	if err := awaitCall(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call = %v", err)
	}
	p.send(t, wireMessage{ID: request.ID, Result: json.RawMessage(`{"ignored":true}`)})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	go func() { done <- p.client.Call(ctx2, "next", nil, nil) }()
	next := p.request(t)
	p.send(t, wireMessage{ID: next.ID, Error: &RPCError{Code: -32000, Message: "expected refusal"}})
	var rpcErr *RPCError
	if err := awaitCall(t, done); !errors.As(err, &rpcErr) || rpcErr.Code != -32000 || rpcErr.Message != "expected refusal" {
		t.Fatalf("next call = %v", err)
	}
}

func TestClientRoutesThreadMessagesAndRefusesUnownedRequests(t *testing.T) {
	p := newProtocolPeer(t)
	sub, err := p.client.Subscribe("thread-a")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := p.client.Subscribe("thread-a"); err == nil {
		t.Fatal("a second subscription replaced the running turn")
	}
	params := json.RawMessage(`{"threadId":"thread-a","text":"hello"}`)
	p.send(t, wireMessage{ID: json.RawMessage(`"request-a"`), Method: "question", Params: params})
	select {
	case <-sub.Wake():
	case <-time.After(3 * time.Second):
		t.Fatal("thread subscriber was not woken")
	}
	in, ok, closed := sub.Next()
	if !ok || closed || in.Method != "question" || !in.IsRequest() || string(in.Params) != string(params) {
		t.Fatalf("thread message = %+v, %v, %v", in, ok, closed)
	}
	p.send(t, wireMessage{ID: json.RawMessage(`"orphan"`), Method: "question", Params: json.RawMessage(`{"threadId":"other"}`)})
	refusal := p.request(t)
	if string(refusal.ID) != `"orphan"` || refusal.Error == nil || refusal.Error.Code != -32601 {
		t.Fatalf("unowned request reply = %+v", refusal)
	}
}

func TestClientCloseReleasesCallsAndDrainsQueuedMessages(t *testing.T) {
	p := newProtocolPeer(t)
	sub, err := p.client.Subscribe("thread-a")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	p.send(t, wireMessage{Method: "notice", Params: json.RawMessage(`{"threadId":"thread-a"}`)})
	select {
	case <-sub.Wake():
	case <-time.After(3 * time.Second):
		t.Fatal("queued message did not arrive")
	}
	done := make(chan error, 1)
	go func() { done <- p.client.Call(context.Background(), "waiting", nil, nil) }()
	p.request(t)
	p.client.Close()
	if err := awaitCall(t, done); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed call = %v", err)
	}
	if in, ok, closed := sub.Next(); !ok || closed || in.Method != "notice" {
		t.Fatalf("queued message was lost on close: %+v, %v, %v", in, ok, closed)
	}
	if _, ok, closed := sub.Next(); ok || !closed || !sub.Done() {
		t.Fatal("drained subscription did not end")
	}
	if err := p.client.Call(context.Background(), "after-close", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close = %v", err)
	}
}
