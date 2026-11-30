package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

func (c *Client) read(ctx context.Context, stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxFrame)
	for scanner.Scan() {
		b := scanner.Bytes()
		if len(b) == 0 {
			continue
		}
		if b[0] != '{' {
			continue
		} // Some CLI builds emit SandboxDebug diagnostics.
		if !json.Valid(b) {
			c.mu.Lock()
			c.err = errors.New("invalid JSON from Claude Code")
			c.mu.Unlock()
			break
		}
		r := Decode(b)
		switch r.Str("type") {
		case "control_response":
			response := r.Obj("response")
			c.mu.Lock()
			ch := c.pending[response.Str("request_id")]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- response:
				default:
				}
			}
		case "control_request":
			id := r.Str("request_id")
			callCtx, cancel := context.WithCancel(ctx)
			c.mu.Lock()
			c.requests[id] = cancel
			c.mu.Unlock()
			go func() {
				defer cancel()
				defer func() { c.mu.Lock(); delete(c.requests, id); c.mu.Unlock() }()
				var v any
				var err error
				if c.Control == nil {
					err = errors.New("no active Claude permission host")
				} else {
					v, err = c.Control(callCtx, r.Obj("request"))
				}
				if callCtx.Err() != nil {
					return
				}
				response := map[string]any{"subtype": "success", "request_id": id, "response": v}
				if err != nil {
					response = map[string]any{"subtype": "error", "request_id": id, "error": err.Error()}
				}
				_ = c.Send(map[string]any{"type": "control_response", "response": response})
			}()
		case "control_cancel_request":
			c.mu.Lock()
			cancel := c.requests[r.Str("request_id")]
			c.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		default:
			c.sub.push(r)
		}
	}
	scanErr := scanner.Err()
	c.stop()
	if scanErr != nil || c.Err() != nil {
		killProcess(c.cmd)
	}
	err := c.cmd.Wait()
	c.mu.Lock()
	if c.err == nil {
		if scanErr != nil {
			c.err = scanErr
		} else if err != nil {
			c.err = fmt.Errorf("claude Code exited: %w (%s)", err, strings.TrimSpace(c.stderr.String()))
		}
	}
	c.mu.Unlock()
	killProcess(c.cmd) // Clean up children left in the owned process group.
	close(c.done)
}
