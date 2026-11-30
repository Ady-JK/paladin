// Package mcp is Paladin's Model Context Protocol client: it launches
// or dials MCP servers (stdio and Streamable HTTP), keeps them alive,
// and exposes their tools to the agent loop.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Client is one live MCP connection.
type Client struct {
	name   string
	tr     transport
	opts   Options
	stderr *tail

	nextID atomic.Int64
	mu     sync.Mutex
	// Each caller removes its pending entry. Failure closes done rather
	// than response channels: dispatch may already hold a channel to send on.
	pending map[string]chan response
	done    chan struct{}
	err     error

	info         Implementation
	instructions string
	version      string
}

// Connect starts (stdio) or dials (HTTP) the server and completes the
// initialize handshake under ctx. On failure everything it started is
// torn down and the error carries the server's stderr tail.
func Connect(ctx context.Context, name string, cfg ServerConfig, opts Options) (*Client, error) {
	c := &Client{name: name, opts: opts, stderr: newTail(16 << 10), pending: map[string]chan response{}, done: make(chan struct{})}
	var err error
	switch cfg.Transport() {
	case TransportStdio:
		c.tr, err = startStdio(cfg, c.dispatch, c.fail, c.logLine)
	case TransportHTTP:
		c.tr, err = newHTTP(cfg, c.dispatch, c.fail)
	default:
		err = fmt.Errorf("server %q: set either command (stdio) or url (http)", name)
	}
	if err != nil {
		return nil, err
	}
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		if t := strings.TrimSpace(c.Stderr()); t != "" {
			return nil, fmt.Errorf("%w; stderr: %s", err, lastLines(t, 6))
		}
		return nil, err
	}
	return c, nil
}

func (c *Client) initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "paladin", "version": ClientVersion},
	}
	raw, err := c.request(ctx, "initialize", params)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var res struct {
		ProtocolVersion string         `json:"protocolVersion"`
		ServerInfo      Implementation `json:"serverInfo"`
		Instructions    string         `json:"instructions"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("initialize: bad result: %w", err)
	}
	if !supportedVersions[res.ProtocolVersion] {
		return fmt.Errorf("initialize: unsupported protocol version %q", res.ProtocolVersion)
	}
	c.info, c.instructions, c.version = res.ServerInfo, res.Instructions, res.ProtocolVersion
	c.tr.setProtocolVersion(res.ProtocolVersion)
	return c.notify(ctx, "notifications/initialized", nil)
}

// ServerInfo is the server's initialize self-description.
func (c *Client) ServerInfo() Implementation { return c.info }

// Instructions are the server's optional usage notes for the model.
func (c *Client) Instructions() string { return c.instructions }

// Done is closed once the connection is dead (exit, I/O error, Close).
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is why the connection died; nil while it is alive.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Stderr is the tail of the server's stderr and log messages.
func (c *Client) Stderr() string { return c.stderr.String() }

// PID is the stdio server's process id; 0 for HTTP.
func (c *Client) PID() int { return c.tr.pid() }

// Close ends the connection and stops a stdio server's process group.
func (c *Client) Close() error {
	err := c.tr.close()
	c.fail(ErrClosed)
	return err
}

// ListTools pages through tools/list.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var all []Tool
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 100; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("tools/list: bad result: %w", err)
		}
		for _, t := range res.Tools {
			if t.Name != "" && !seen[t.Name] {
				seen[t.Name] = true
				all = append(all, t)
			}
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			return all, nil
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool runs tools/call. A JSON-RPC error answer (unknown tool, bad
// arguments) is a tool failure the model can act on, so it comes back
// as an error result; only transport problems and ctx return an error.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (CallResult, error) {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	raw, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) {
		return CallResult{IsError: true, Content: []Content{{Type: "text", Text: rpcErr.Message}}}, nil
	}
	if err != nil {
		return CallResult{}, err
	}
	var res CallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return CallResult{}, fmt.Errorf("tools/call: bad result: %w", err)
	}
	return res, nil
}
