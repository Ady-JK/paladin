package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/mcp"
)

func TestMCPAddRPCDecodesBeforeRuntimeAccess(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		syntax    bool
	}{
		{"syntax", "{", true},
		{"array", "[]", false},
		{"scope type", `{"scope":false}`, false},
		{"folder type", `{"cwd":42}`, false},
		{"servers type", `{"servers":{}}`, false},
		{"server name type", `{"servers":[{"name":false}]}`, false},
		{"server config type", `{"servers":[{"config":{"command":42}}]}`, false},
		{"replace type", `{"replace":"true"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := methods["mcpAdd"].handle(nil, parseArgs(json.RawMessage(tc.raw)))
			if result != nil || err == nil || !strings.HasPrefix(err.Error(), "invalid params: ") {
				t.Fatalf("invalid params reached runtime: %v, %v", result, err)
			}
			var syntax *json.SyntaxError
			var wrongType *json.UnmarshalTypeError
			if tc.syntax && !errors.As(err, &syntax) || !tc.syntax && !errors.As(err, &wrongType) {
				t.Fatalf("decoding error lost its cause: %T, %v", err, err)
			}
		})
	}
}

func TestMCPAddRPCEmptyParamsReachRuntimeValidation(t *testing.T) {
	rt := testRuntime(t)
	t.Cleanup(func() { rt.ShutdownTurns(3 * time.Second) })
	for _, raw := range []string{"", "null", "{}", `{"servers":null}`, `{"servers":[],"future":true}`} {
		t.Run(raw, func(t *testing.T) {
			_, err := methods["mcpAdd"].handle(rt, parseArgs(json.RawMessage(raw)))
			if err == nil || err.Error() != "no servers to add" {
				t.Fatalf("empty server list changed validation: %v", err)
			}
		})
	}
	cfg := decodeAs[mcp.ConfigFile](t, callUnary(rt, "config", "mcpConfig", map[string]string{"scope": "global"}))
	if cfg.Exists {
		t.Fatal("refused server additions created a config file")
	}
}

func TestMCPParseRPCUsesLenientTextField(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", "{", "{}", `{"text":false}`} {
		t.Run(raw, func(t *testing.T) {
			result, err := methods["mcpParse"].handle(nil, parseArgs(json.RawMessage(raw)))
			if result != nil || err == nil || err.Error() != "paste a command, URL or mcp.json snippet" {
				t.Fatalf("missing text changed parser error: %v, %v", result, err)
			}
		})
	}
	raw := json.RawMessage(`{"text":"{\"mcpServers\":{\"fixture\":{\"command\":\"fixture-mcp\",\"args\":[\"--stdio\"]}}}","future":true}`)
	result, err := methods["mcpParse"].handle(nil, parseArgs(raw))
	if err != nil {
		t.Fatal(err)
	}
	servers := result.(map[string]any)["servers"].([]mcp.NamedServer)
	if len(servers) != 1 || servers[0].Name != "fixture" || servers[0].Config.Command != "fixture-mcp" || len(servers[0].Config.Args) != 1 || servers[0].Config.Args[0] != "--stdio" {
		t.Fatalf("parsed snippet changed: %+v", servers)
	}
}
