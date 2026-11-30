package main

import (
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Ady-JK/paladin/core/internal/runtime"
)

func TestRPCRegistriesHaveIndependentEntries(t *testing.T) {
	first := newMethods(newTerminalHub(func(terminalEvent) {}))
	second := newMethods(newTerminalHub(func(terminalEvent) {}))
	original := first["ping"]
	defer func() { first["ping"] = original }()
	changed := original
	changed.handle = func(*runtime.AgentRuntime, args) (any, error) { return "first host", nil }
	first["ping"] = changed
	result, err := second["ping"].handle(nil, args{})
	if err != nil || !reflect.DeepEqual(result, map[string]bool{"ok": true}) {
		t.Fatalf("changing one host's registry changed another: %v, %v", result, err)
	}
}

func TestDispatcherUsesSuppliedRegistry(t *testing.T) {
	for _, name := range []string{"first host", "second host"} {
		t.Run(name, func(t *testing.T) {
			table := map[string]rpcMethod{
				"ping": {class: runInline, handle: func(*runtime.AgentRuntime, args) (any, error) { return name, nil }},
			}
			got := newResponses()
			d := newDispatcher(nil, table, got.out, dispatchLimits{Workers: 1, LongWorkers: 1, MaxPending: 8})
			defer d.close(time.Second)
			d.dispatch(request("ping", "ping", nil))
			response := got.await(t, "ping", time.Second)
			if !response.OK || response.Result != name {
				t.Fatalf("dispatcher ignored its registry: %+v", response)
			}
		})
	}
}

func TestTerminalRPCUsesBoundHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var firstOutput, secondOutput strings.Builder
		first := newTerminalHub(func(terminalEvent) {})
		second := newTerminalHub(func(terminalEvent) {})
		first.entries["same-id"] = &terminalProcess{sessionID: "session", input: newTerminalInput(&firstOutput)}
		second.entries["same-id"] = &terminalProcess{sessionID: "session", input: newTerminalInput(&secondOutput)}
		tables := []map[string]rpcMethod{newMethods(first), newMethods(second)}
		for i, data := range []string{"first input", "second input"} {
			req := request("write", "terminalWrite", map[string]string{"sessionId": "session", "terminalId": "same-id", "data": data})
			result, err := tables[i]["terminalWrite"].handle(nil, parseArgs(req.Params))
			if result != true || err != nil {
				t.Errorf("terminal input for host %d = %v, %v", i, result, err)
			}
		}
		wrongOwner := request("wrong-owner", "terminalWrite", map[string]string{"sessionId": "other", "terminalId": "same-id", "data": "wrong owner"})
		result, err := tables[0]["terminalWrite"].handle(nil, parseArgs(wrongOwner.Params))
		if result != true || err == nil || err.Error() != "terminal not found for this session" {
			t.Errorf("terminal ownership response changed: %v, %v", result, err)
		}
		synctest.Wait()
		if firstOutput.String() != "first input" || secondOutput.String() != "second input" {
			t.Fatalf("terminal input crossed host boundaries: %q, %q", firstOutput.String(), secondOutput.String())
		}
	})
}
