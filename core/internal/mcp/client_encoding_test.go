package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParameterEncodingFailureDoesNotSend(t *testing.T) {
	encodeErr := errors.New("fixture parameter encoding failed")
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"channel", make(chan struct{})},
		{"function", func() {}},
		{"non-finite", math.NaN()},
		{"invalid raw JSON", json.RawMessage(`{"unfinished":`)},
		{"custom marshaler", rejectedParameters{encodeErr}},
	} {
		for _, kind := range []string{"request", "notification"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				c, tr := encodingClient(t)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				tr.err = errors.New("fixture transport must not be reached")
				var err error
				if kind == "request" {
					_, err = c.request(ctx, "fixture/params", tc.value)
				} else {
					err = c.notify(ctx, "fixture/params", tc.value)
				}
				_, want := json.Marshal(tc.value)
				if err == nil || !strings.Contains(err.Error(), want.Error()) {
					t.Errorf("encoding error was lost: got %v, want cause %v", err, want)
				}
				if err != nil && !strings.Contains(err.Error(), "fixture/params") {
					t.Errorf("encoding error lost the method context: %v", err)
				}
				if tc.name == "custom marshaler" && !errors.Is(err, encodeErr) {
					t.Errorf("encoding error cause was lost: %v", err)
				}
				if len(tr.frames) != 0 {
					t.Errorf("invalid parameters reached the transport: %s", tr.frames)
				}
				c.mu.Lock()
				pending := len(c.pending)
				c.mu.Unlock()
				if pending != 0 || c.Err() != nil {
					t.Errorf("encoding failure left pending=%d or retired the client: %v", pending, c.Err())
				}
				tr.err = nil
				if err := c.Ping(ctx); err != nil {
					t.Fatalf("valid request after encoding failure: %v", err)
				}
				id := 1
				if kind == "request" {
					id = 2 // request IDs are allocated before encoding, as before
				}
				wantFrame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"ping"}`, id)
				if len(tr.frames) != 1 || string(tr.frames[0]) != wantFrame {
					t.Errorf("following request ID/frame changed: %s; want %s", tr.frames, wantFrame)
				}
			})
		}
	}
}

func TestParameterEncodingPreservesWireValues(t *testing.T) {
	var typedNil map[string]string
	for _, tc := range []struct {
		name   string
		value  any
		params string
	}{
		{"omitted", nil, ""},
		{"typed nil", typedNil, `,"params":null`},
		{"empty object", map[string]any{}, `,"params":{}`},
		{"empty array", []any{}, `,"params":[]`},
		{"false", false, `,"params":false`},
		{"zero", 0, `,"params":0`},
		{"empty text", "", `,"params":""`},
		{"raw null", json.RawMessage(`null`), `,"params":null`},
		{"raw object", json.RawMessage(`{ "value": "fixture" }`), `,"params":{"value":"fixture"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, tr := encodingClient(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := c.request(ctx, "fixture/params", tc.value); err != nil {
				t.Fatal(err)
			}
			if err := c.notify(ctx, "fixture/params", tc.value); err != nil {
				t.Fatal(err)
			}
			want := []string{
				`{"jsonrpc":"2.0","id":1,"method":"fixture/params"` + tc.params + `}`,
				`{"jsonrpc":"2.0","method":"fixture/params"` + tc.params + `}`,
			}
			if len(tr.frames) != len(want) {
				t.Fatalf("sent %d frames, want %d", len(tr.frames), len(want))
			}
			for i, frame := range tr.frames {
				if string(frame) != want[i] {
					t.Errorf("frame %d: got %s want %s", i, frame, want[i])
				}
			}
		})
	}
}

func TestInvalidToolArgumentsDoNotReachHTTPServer(t *testing.T) {
	var calls atomic.Int32
	c := protocolClient(t, Options{}, func(w http.ResponseWriter, request wireMessage) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"valid reply"}]}}`, request.ID)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := c.CallTool(ctx, "echo", json.RawMessage(`{"unfinished":`))
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) || calls.Load() != 0 {
		t.Errorf("invalid arguments were not rejected before HTTP: err=%v calls=%d", err, calls.Load())
	}
	if c.Err() != nil {
		t.Fatalf("encoding failure retired the client: %v", c.Err())
	}
	res, err := c.CallTool(ctx, "echo", json.RawMessage(`{}`))
	if err != nil || res.Text() != "valid reply" {
		t.Fatalf("valid call after encoding failure changed: %+v, %v", res, err)
	}
}

func TestClosedClientErrorPrecedesParameterEncoding(t *testing.T) {
	c, tr := encodingClient(t)
	retired := errors.New("fixture connection retired")
	c.fail(retired)
	_, err := c.CallTool(context.Background(), "echo", json.RawMessage(`{"unfinished":`))
	if err != retired || len(tr.frames) != 0 || c.nextID.Load() != 0 {
		t.Fatalf("closed request changed: err=%v frames=%s nextID=%d", err, tr.frames, c.nextID.Load())
	}
}

type rejectedParameters struct{ err error }

func (p rejectedParameters) MarshalJSON() ([]byte, error) { return nil, p.err }

type encodingTransport struct {
	frames  [][]byte
	err     error
	deliver func([]byte)
}

func (t *encodingTransport) send(_ context.Context, msg []byte) error {
	t.frames = append(t.frames, append([]byte(nil), msg...))
	if t.err != nil {
		return t.err
	}
	var request wireMessage
	if err := json.Unmarshal(msg, &request); err != nil {
		return err
	}
	if len(request.ID) > 0 {
		t.deliver([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, request.ID)))
	}
	return nil
}

func (*encodingTransport) close() error              { return nil }
func (*encodingTransport) pid() int                  { return 0 }
func (*encodingTransport) setProtocolVersion(string) {}

func encodingClient(t *testing.T) (*Client, *encodingTransport) {
	t.Helper()
	tr := &encodingTransport{}
	c := &Client{tr: tr, done: make(chan struct{}), pending: map[string]chan response{}}
	tr.deliver = c.dispatch
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c, tr
}
