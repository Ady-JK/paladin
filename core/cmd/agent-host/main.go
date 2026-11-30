// agent-host is the stdio sidecar the Electron main process spawns.
// Protocol is JSONL: one JSON object per line.
//
// Electron -> Go (stdin):
//
//	{"id":1,"method":"listProviders","params":{}}
//	{"id":2,"method":"submitChat","params":{"sessionId":"...","message":"hi","cwd":"/tmp/proj"}}
//
// Go -> Electron (stdout):
//
//	response: {"id":1,"ok":true,"result":[...]} | {"id":1,"ok":false,"error":"..."}
//	event:    {"event":"chat/delta","seq":7,"sessionId":"...","turnId":"...","delta":"..."}
//	          {"event":"turn/done","seq":9,"sessionId":"...","turnId":"...","turn":{...}}
//
// Control calls answer inline; other requests run on a bounded pool,
// in order per session (see dispatcher.go). Turns run in the background and
// stream events (see desktop-app/PROTOCOL.md). Logs go to stderr so
// stdout stays pure JSONL.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Ady-JK/paladin/core/internal/config"
	"github.com/Ady-JK/paladin/core/internal/errlog"
	"github.com/Ady-JK/paladin/core/internal/runtime"
)

func main() {
	dataDir := config.DataDir()
	initLogging(dataDir)
	output := newProtocolOutput(os.Stdout)
	rt := runtime.New(dataDir, config.NewConfig(dataDir))
	// Direct PTY delivery retains backpressure when the renderer falls behind.
	terminals := newTerminalHub(func(e terminalEvent) { output.emit(e) })
	defer terminals.closeAll()
	installTurnSink(rt, output)
	installMCPSink(rt, output)
	installToolsSink(rt, output)
	installAgentsSink(rt, output)
	installBrowserSink(rt, output)
	rt.StartMCP()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go handleSignals(rt, terminals, sigs, os.Exit)

	fmt.Fprintf(os.Stderr, "agent-host ready dir=%s\n", rt.GetWorkspace())

	methods := newMethods(terminals)
	requests := newDispatcher(rt, methods, output.emitResponse, defaultLimits)
	err := readLines(os.Stdin, maxRequestLine, func(line []byte) {
		if len(line) == 0 {
			return
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			logf("WARN bad request line: %v", err)
			errlog.Global(dataRoot, "protocol:bad-request", err.Error()+"\n"+clipLog(line))
			return
		}
		requests.dispatch(&req)
	}, func(prefix []byte) {
		logf("WARN request line over %d bytes refused", maxRequestLine)
		if id := requestIDFromPrefix(prefix); id != nil {
			output.emitResponse(errResponse(id, fmt.Sprintf("request is larger than %d bytes", maxRequestLine)))
		}
	})
	if err != nil {
		logf("WARN read stdin: %v", err)
		errlog.Global(dataRoot, "protocol:stdin", err.Error())
	}
	// The client is gone: stop every turn and let them persist.
	rt.ShutdownTurns(20 * time.Second)
	// Admitted requests may still be searching sessions, so the index is
	// released only after they finish. After a timed-out drain the process
	// exit releases it instead of changing what those searches see.
	if requests.close(10 * time.Second) {
		if err := rt.ReleaseSessionIndex(); err != nil {
			logf("WARN %v", err)
			errlog.Global(dataRoot, "shutdown:session-index", err.Error())
		}
	}
	output.notices.flush()
}

// handleSignals treats SIGTERM/SIGINT like the client hanging up: stop
// every turn so it persists what it did, then exit cleanly.
func handleSignals(rt *runtime.AgentRuntime, terminals *terminalHub, sigs <-chan os.Signal, exit func(int)) {
	sig, ok := <-sigs
	if !ok {
		return
	}
	logf("agent-host: %v, stopping turns", sig)
	terminals.closeAll()
	rt.ShutdownTurns(10 * time.Second)
	exit(0)
}

// clipLog is a request line for the error log: bounded, since a line can be
// megabytes (an attachment) and only its start says what went wrong.
func clipLog(line []byte) string {
	const max = 4096
	if len(line) <= max {
		return string(line)
	}
	return string(line[:max]) + "…"
}
