package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

func (c *Client) Send(v any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return c.send(ctx, v)
}

func (c *Client) send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// A blocked pipe write must not pin shutdown behind the writer lock.
	// Timing out a write retires the transport: a partial JSON frame cannot
	// safely be followed by another request.
	// A context that is already done must not retire the process: AfterFunc
	// would run at once, and a turn cancelled before its first write would
	// kill the CLI a later turn reuses.
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.stdin.Close(); terminateProcess(c.cmd) })
	defer stop()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	_, err = c.stdin.Write(append(b, '\n'))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
func (c *Client) Prompt(content any, id string) error {
	return c.Send(map[string]any{"type": "user", "uuid": id, "parent_tool_use_id": nil, "message": map[string]any{"role": "user", "content": content}})
}
func (c *Client) Call(ctx context.Context, request any) (Raw, error) {
	id := fmt.Sprintf("paladin-%d", c.next.Add(1))
	ch := make(chan Raw, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if err := c.send(ctx, map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		if r.Str("subtype") == "error" {
			return nil, errors.New(r.Str("error"))
		}
		return r.Obj("response"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		if err := c.Err(); err != nil {
			return nil, err
		}
		return nil, ErrClosed
	}
}
