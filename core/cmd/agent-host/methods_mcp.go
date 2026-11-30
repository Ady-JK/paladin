// MCP RPC decoding and delegation. The central registry stays in methods.go.

package main

import (
	"github.com/Ady-JK/paladin/core/internal/mcp"
	"github.com/Ady-JK/paladin/core/internal/runtime"
)

func rpcMCPList(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPList(a.str("cwd")), nil
}

func rpcMCPConfig(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPConfig(a.str("scope"), a.str("cwd"))
}

func rpcMCPSetConfig(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPSetConfig(a.str("scope"), a.str("cwd"), a.str("text"))
}

func rpcMCPSetEnabled(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPSetEnabled(a.str("scope"), a.str("cwd"), a.str("name"), a.flag("enabled"))
}

func rpcMCPRestart(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPRestart(a.str("scope"), a.str("cwd"), a.str("name"))
}

func rpcMCPRemove(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPRemove(a.str("scope"), a.str("cwd"), a.str("name"))
}

func rpcMCPTrust(rt *runtime.AgentRuntime, a args) (any, error) {
	return rt.MCPTrust(a.str("cwd"), a.flag("trust"), a.str("fingerprint"))
}

func rpcMCPParse(rt *runtime.AgentRuntime, a args) (any, error) {
	list, err := mcp.ParseSnippet(a.str("text"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"servers": list}, nil
}

func rpcMCPAdd(rt *runtime.AgentRuntime, a args) (any, error) {
	var p struct {
		Scope   string            `json:"scope"`
		Cwd     string            `json:"cwd"`
		Servers []mcp.NamedServer `json:"servers"`
		Replace bool              `json:"replace"`
	}
	if err := a.decode(&p); err != nil {
		return nil, err
	}
	return rt.MCPAdd(p.Scope, p.Cwd, p.Servers, p.Replace)
}
