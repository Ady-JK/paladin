// JSON-RPC request lifetimes, cancellation and inbound message routing.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// transport moves raw JSON-RPC messages. Inbound messages go to the
// deliver callback given at construction; a dead transport calls fail
// exactly once.
type transport interface {
	send(ctx context.Context, msg []byte) error
	close() error
	pid() int
	setProtocolVersion(v string)
}

type response struct {
	result json.RawMessage
	err    *RPCError
}

type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Ping checks the server answers.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.request(ctx, "ping", nil)
	return err
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	id := c.nextID.Add(1)
	key := strconv.FormatInt(id, 10)
	ch := make(chan response, 1)
	c.mu.Lock()
	c.pending[key] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
	}()
	msg, err := marshalMessage(wireMessage{JSONRPC: "2.0", ID: json.RawMessage(key), Method: method}, params)
	if err != nil {
		return nil, err
	}
	if err := c.tr.send(ctx, msg); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if derr := c.Err(); derr != nil {
			return nil, derr
		}
		return nil, err
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return r.result, nil
	case <-ctx.Done():
		if method != "initialize" {
			c.cancelRequest(key, ctx.Err())
		}
		return nil, ctx.Err()
	case <-c.done:
		// A reply may have raced the death; prefer it.
		select {
		case r := <-ch:
			if r.err != nil {
				return nil, r.err
			}
			return r.result, nil
		default:
		}
		return nil, c.Err()
	}
}

func (c *Client) cancelRequest(key string, why error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	reason := "cancelled"
	if errors.Is(why, context.DeadlineExceeded) {
		reason = "timed out"
	}
	_ = c.notify(ctx, "notifications/cancelled", map[string]any{"requestId": json.RawMessage(key), "reason": reason})
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	msg, err := marshalMessage(wireMessage{JSONRPC: "2.0", Method: method}, params)
	if err != nil {
		return err
	}
	return c.tr.send(ctx, msg)
}

func marshalMessage(m wireMessage, params any) ([]byte, error) {
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("encode %s params: %w", m.Method, err)
		}
		m.Params = raw
	}
	return json.Marshal(m)
}

// dispatch routes one inbound message; transports call it.
func (c *Client) dispatch(raw []byte) {
	var m wireMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		c.logLine("unparseable message from server: " + truncate(string(raw), 200))
		return
	}
	switch {
	case m.Method == "" && len(m.ID) > 0:
		c.mu.Lock()
		ch := c.pending[idKey(m.ID)]
		c.mu.Unlock()
		if ch != nil {
			// One reply is enough. A duplicate must not stall the transport
			// while the caller has not yet drained its queued response.
			select {
			case ch <- response{result: m.Result, err: m.Error}:
			default:
			}
		}
	case m.Method != "" && len(m.ID) > 0:
		go c.answer(m)
	case m.Method == "notifications/tools/list_changed":
		if c.opts.OnToolsChanged != nil {
			go c.opts.OnToolsChanged()
		}
	case m.Method == "notifications/message":
		var p struct {
			Level string          `json:"level"`
			Data  json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(m.Params, &p)
		c.logLine("[" + p.Level + "] " + truncate(string(p.Data), 500))
	}
}

// idKey normalizes a JSON-RPC id so 7 and "7" match ours.
func idKey(id json.RawMessage) string {
	var s string
	if json.Unmarshal(id, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(id))
}

// answer replies to a server-initiated request. Paladin declares no
// client capabilities, so only ping is served.
func (c *Client) answer(m wireMessage) {
	reply := wireMessage{JSONRPC: "2.0", ID: m.ID}
	if m.Method == "ping" {
		reply.Result = json.RawMessage("{}")
	} else {
		reply.Error = &RPCError{Code: -32601, Message: "method not found: " + m.Method}
	}
	msg, _ := json.Marshal(reply)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.tr.send(ctx, msg)
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	if err == nil {
		err = ErrClosed
	}
	c.err = err
	close(c.done)
}
