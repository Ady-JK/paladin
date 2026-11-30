// MCP protocol values and the public data exchanged with servers.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ProtocolVersion is the MCP revision Paladin asks for; servers may
// answer with any of supportedVersions.
const ProtocolVersion = "2025-06-18"

var supportedVersions = map[string]bool{"2025-06-18": true, "2025-03-26": true, "2024-11-05": true}

// ClientVersion is reported to servers in clientInfo.
var ClientVersion = "0.8"

// ErrClosed is the connection error after Close.
var ErrClosed = errors.New("connection closed")

// Implementation is a server's self-description from initialize.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Annotations are a tool's behaviour hints. They are hints, not
// guarantees: the permission gate only uses them to skip a prompt.
type Annotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// ReadOnly reports an explicit readOnlyHint.
func (a Annotations) ReadOnly() bool { return a.ReadOnlyHint != nil && *a.ReadOnlyHint }

// Destructive reports an explicit destructiveHint on a tool that is not
// read-only. The spec defaults it to true, but most servers never set
// it, so only an explicit hint counts.
func (a Annotations) Destructive() bool {
	return !a.ReadOnly() && a.DestructiveHint != nil && *a.DestructiveHint
}

// Tool is one tools/list entry.
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations Annotations     `json:"annotations,omitempty"`
}

// ResourceContents is an embedded resource body.
type ResourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// Content is one tools/call content block.
type Content struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	MimeType string            `json:"mimeType,omitempty"`
	Data     string            `json:"data,omitempty"`
	URI      string            `json:"uri,omitempty"`
	Name     string            `json:"name,omitempty"`
	Resource *ResourceContents `json:"resource,omitempty"`
}

// CallResult is a tools/call result.
type CallResult struct {
	Content           []Content       `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
}

// Text joins the text blocks.
func (r CallResult) Text() string {
	var parts []string
	for _, c := range r.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// RPCError is a JSON-RPC error answer.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

// Options are client callbacks; all are optional and may be called
// from any goroutine.
type Options struct {
	// OnToolsChanged fires asynchronously on notifications/tools/list_changed;
	// it does not block the protocol reader.
	OnToolsChanged func()
	// OnLog receives each stderr line and server log message.
	OnLog func(line string)
}
