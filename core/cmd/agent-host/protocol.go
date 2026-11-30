package main

import (
	"encoding/json"
	"fmt"

	"github.com/Ady-JK/paladin/core/internal/errlog"
	"github.com/Ady-JK/paladin/core/internal/jsonx"
	"github.com/Ady-JK/paladin/core/internal/mcp"
	"github.com/Ady-JK/paladin/core/internal/runtime"
	"github.com/Ady-JK/paladin/core/internal/tools"
)

type Request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type Response struct {
	ID     json.RawMessage `json:"id"`
	OK     bool            `json:"ok"`
	Result any             `json:"result,omitempty"`
	Error  *string         `json:"error,omitempty"`
}

// encodeResponse marshals a response. A result that cannot be encoded (a
// NaN, say) becomes an error answer for the same id rather than an empty
// object, so the client is never left waiting for it.
func encodeResponse(r Response) []byte {
	data, err := jsonx.Marshal(r)
	if err != nil {
		data, err = jsonx.Marshal(errResponse(r.ID, "encode response: "+err.Error()))
		if err != nil {
			return []byte(`{"id":null,"ok":false,"error":"encode response failed"}`)
		}
	}
	return data
}

func okResponse(id json.RawMessage, result any) Response {
	return Response{ID: id, OK: true, Result: result}
}

func errResponse(id json.RawMessage, msg string) Response {
	if msg == "" {
		msg = "unknown error"
	}
	return Response{ID: id, OK: false, Error: &msg}
}

func runHandler(rt *runtime.AgentRuntime, methods map[string]rpcMethod, req *Request, a args) Response {
	method, ok := methods[req.Method]
	if !ok {
		// A method the host does not know is a protocol mismatch worth a
		// record: it names exactly what the client asked for.
		errlog.Global(dataRoot, "rpc:unknown", req.Method+" "+clipLog(req.Params))
		return errResponse(req.ID, fmt.Sprintf("unknown method %q", req.Method))
	}
	result, err := method.handle(rt, a)
	if err != nil {
		logRequestError(rt, req.Method, a, err)
		return errResponse(req.ID, err.Error())
	}
	return okResponse(req.ID, result)
}

// logRequestError records a failed request. Anything with a session id
// lands in that session's error.log; everything else (startup, config,
// listing) goes to <data>/logs/errors.log. Both keep the raw text: this
// is the trail a later bug report reads.
func logRequestError(rt *runtime.AgentRuntime, method string, a args, err error) {
	source := "rpc:" + method
	if id := a.str("sessionId"); id != "" {
		if dir := rt.SessionDir(id, a.str("cwd")); dir != "" {
			errlog.Append(dir, source, err)
			return
		}
	}
	for _, key := range []string{"session", "id"} {
		if id := a.str(key); id != "" {
			if dir := rt.SessionDir(id, a.str("cwd")); dir != "" {
				errlog.Append(dir, source, err)
				return
			}
		}
	}
	errlog.Global(dataRoot, source, err.Error())
}

// installTurnSink streams every hub event (chat/* and turn/*) to the client.
func installTurnSink(rt *runtime.AgentRuntime, output *protocolOutput) {
	rt.SetTurnSink(func(e runtime.TurnEvent) { output.emit(e) })
}

// installMCPSink streams MCP server status changes as mcp/status.
func installMCPSink(rt *runtime.AgentRuntime, output *protocolOutput) {
	rt.SetMCPSink(func(s mcp.ServerStatus) { output.notices.push(runtime.MCPEvent{Event: "mcp/status", Server: s}) })
}

// installToolsSink streams tools/pending events.
func installToolsSink(rt *runtime.AgentRuntime, output *protocolOutput) {
	rt.SetToolsSink(output.emitToolsEvent)
}

func (o *protocolOutput) emitToolsEvent(e runtime.ToolsEvent) { o.notices.push(e) }

// installAgentsSink streams agents/changed events (subagent spawned or
// changed status).
func installAgentsSink(rt *runtime.AgentRuntime, output *protocolOutput) {
	rt.SetAgentsSink(output.emitAgentsEvent)
}

func installBrowserSink(rt *runtime.AgentRuntime, output *protocolOutput) {
	rt.SetBrowserSink(func(req tools.BrowserRequest) { output.emit(req) })
}

func (o *protocolOutput) emitAgentsEvent(e runtime.AgentsEvent) { o.notices.push(e) }
