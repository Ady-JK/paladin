# Resource lifetimes

This map records inspected ownership and shutdown contracts. The Go AST
inventory, refreshed at the Codex metadata checkpoint, found 59 explicit launch
sites across non-test source, including one in the dummy MCP server. Build-tagged
source is included; test files and testdata are excluded. This counts source
locations, not concurrently running workers or library/timer-created goroutines.
Ownership review is partial; the remaining paths are listed below.

## Inspected execution paths

| Resource | Owner and completion | Cancellation and waiting | Evidence |
| --- | --- | --- | --- |
| Provider stream | Each model round creates one `providerStream`. Its worker publishes one buffered result and closes the chunk channel. Message and definition slices are copied before launch. | The caller defers cancellation of the stream context. Tool rounds wait for the provider result; plain rounds retain their earlier return on retry/error. Providers receive the derived turn context and the client's done channel. | [Stream owner](../core/internal/agent/provider_stream.go), [collectors](../core/internal/agent/loop.go), `provider_stream_test.go`, `panic_test.go`, `plainempty_test.go`. |
| Concurrent tools | `execBatch` owns its wait group and result slots. `batchEnd` limits parallel-safe runs to eight calls; exclusive calls are barriers. Completion is journaled under the batch journal's mutex. | Every launched call finishes before `execBatch` returns. Each tool receives the turn's cancellation context through `ToolCtx`. | [Batch execution](../core/internal/agent/toolcalls.go), `parallel_test.go`. |
| Request pools and stop helpers | `newDispatcher` owns the normal/long pool workers and admitted session-stop helpers in one completion group. Stop admission registers under the same mutex that seals shutdown, before launch. Lane queues and turn-start gates preserve request/stop ordering. | On EOF, `close` closes both queues and includes accepted stop helpers in its existing grace-period wait. Late helpers are refused; the dispatcher sends the established shutdown error. Timeout does not cancel admitted work, and repeated close calls return immediately. The wait helper exits when the completion group finishes. Signal-driven exit and blocked output retain separate limitations. | [Dispatcher](../core/cmd/agent-host/dispatcher.go), `dispatcher_lifecycle_test.go`, `TestDispatcherCloseDrains`, `TestStopDoesNotBlockTheRequestLoop`, `TestStdioShutdownAnswersAdmittedStops`. |
| Turn execution and chunk forwarding | The hub owns each active turn and its independent context. `drive` closes its chunk channel and joins the forwarder before finishing the turn. Its running group tracks the driver. | `StopSession` cancels turns. `Shutdown` stops work and waits within its deadline. Turns intentionally outlive the short request that submitted them. | [Hub](../core/internal/runtime/hub.go), `TestHubShutdownStopsEverything`, `TestHubStopSessionStopsRunningAndDropsQueue`. |
| Hub completion callbacks | One hub drainer processes the completion queue in order and closes its idle channel when empty. | `SettleDone` and shutdown bound the wait for callbacks. A callback owns its own work and must return; the wait does not interrupt it. | [Completion queue](../core/internal/runtime/hub.go), `TestHubSettleDoneWaitsForASlowCallback`. |
| Turn-event delivery | `eventWriter` owns one transient drain goroutine and an idle channel per drain. It preserves critical events and requests resync after dropping recoverable stream data. | `flush` bounds the wait, including for a blocked sink. It does not cancel the sink. Sink panics are recovered at delivery. | [Event writer](../core/internal/runtime/hub_events.go), `TestStalledSinkDoesNotBlockTheHub`, `TestShutdownFlushesEvents`. |
| JSONL output and notice outbox | `main` creates one `protocolOutput` with stdout and passes it to response, turn, browser, terminal and state-event producers. Its mutex serializes complete frames. Its outbox starts one drainer while notices are queued; that drainer exits on an empty queue and signals waiters. | Direct writes retain backpressure; notice publication queues without waiting on the stream. EOF cleanup flushes notices after the existing runtime/dispatcher shutdown waits. Flush has no timeout; a blocked writer must make progress. Signal exit adds no flush or join. The caller owns the writer's lifetime, and failed writes retain best-effort delivery without retries. | [Output owner](../core/cmd/agent-host/protocol_output.go), [outbox](../core/cmd/agent-host/outbox.go), `protocol_output_test.go`, `TestOutboxNeverBlocksThePusher`. |
| Hook processes | Each `Engine.Run` invocation owns its handler workers and joins them before merging results in configuration order. | Each handler derives a deadline from the caller context. `exec.CommandContext` cancels the process group; `WaitDelay` bounds inherited-pipe cleanup. | [Hook execution](../core/internal/hooks/run.go), `TestCancelledContextStopsHooks`, `TestHandlersRunInParallelAndDedupe`. |
| Codex discovery | One runtime-owned `codexDiscovery` holds the once guard, worker group, pacing and last-synced timestamps. Every pause owns and stops its timer. | Shutdown cancels `sideCtx` under the discovery lifecycle mutex, then joins the worker. A late start sees cancellation and cannot add work after that join. Production retains the one-second first pause and minute between scans. | [Discovery](../core/internal/runtime/codex_discovery.go), [shutdown](../core/internal/runtime/turns.go), `TestCodexDiscoveryPacingIsRuntimeOwned`, `TestCodexDiscoveryStopsCleanlyAtShutdown`. |
| Claude discovery | The runtime's once guard starts one local-file discovery worker, with a minute ticker stopped on exit. The first scan runs immediately. | Shutdown cancels `sideCtx` under the lifecycle mutex and waits for the worker. Cancellation is checked between imports; a filesystem scan must return before the worker can exit. Tests cover real worker import, concurrent startup/shutdown, late starts and worker completion. | [Claude discovery](../core/internal/runtime/claude_sessions.go), [worker tests](../core/internal/runtime/claude_discovery_test.go), `TestClaudeDiscoveryImportAndTombstones`. |
| Linked-session open sync | Each runtime's `openSessionSyncs` owns a typed map of pending refreshes. Admission checks the supplied runtime context under the map lock before registering work. One worker per session removes its entry before closing its completion channel. Work and waiting happen outside the map lock. | Deletion waits up to 20 seconds for the refresh active at lookup. The waiter owns and stops its timer; a timeout does not cancel or forget the worker. Codex reads derive a 15-second timeout from `sideCtx`; Claude sync reads files. Both check runtime cancellation inside the persistence gate before mutation. Shutdown does not join these workers or interrupt held locks or file I/O. | [Refresh owner](../core/internal/runtime/session_open_sync.go), [session open/delete](../core/internal/runtime/sessions.go), [Codex sync](../core/internal/runtime/codex_sync.go), [Claude reconciliation](../core/internal/runtime/claude_sync.go), `session_open_sync_test.go`, `TestOpeningALinkedSessionSyncsInTheBackground`, `TestDeletingAJustOpenedSessionWaitsForItsBackgroundSync`, `claude_sync_cancel_test.go`. |
| Interactive terminal input | Each `terminalProcess` constructs one `terminalInput` with its PTY writer. The input owner starts at most one drainer while work is queued. The 1 MiB limit counts pending bytes, excluding the current write. | The worker exits when empty or after a write error. An error drops pending input; a subsequent send can start another worker. The process reader owns closing the PTY and thereby releasing blocked writes. There is no separate input cancellation or join. | [Input owner](../core/cmd/agent-host/terminal_input.go), `terminal_input_test.go`, the existing pipe-backed `TestTerminalWriteNeverBlocksTheCaller` and `TestTerminalWriteDeliversQueuedInputInOrder`. |
| Interactive terminal process/output | `terminalHub` owns entries, per-session starting counts and its initialized PTY launcher. Admission counts both published and starting terminals toward the existing 32/8 limits and records the close generation under its lock. Failed launches release their slot; publication transfers the slot to an entry atomically and retires a process missed by close-all. The reader sends base64 chunks directly to the sink, closes the PTY after reading ends, calls `cmd.Wait`, removes the entry and publishes exit. | `close` and `closeAll` retain best-effort shell/group signaling without joining spawn, reader or writer. A held launch must return before late cleanup can run; fresh starts after close-all remain allowed. Direct output retains backpressure, so a blocked sink can delay reads, PTY close and reaping. Unix tests cover capacity reservation/failure/publication, same-group children, a held real-PTY launch across close-all, subsequent starts and blocked output. Job-control groups and other platform guarantees remain under review. | [Terminal hub](../core/cmd/agent-host/terminal.go), [capacity tests](../core/cmd/agent-host/terminal_capacity_unix_test.go), [Unix group kill](../core/cmd/agent-host/terminal_kill_unix.go), [startup tests](../core/cmd/agent-host/terminal_start_unix_test.go), [process tests](../core/cmd/agent-host/terminal_process_unix_test.go), `TestStandaloneTerminalStdioProtocol`, `TestTerminalPTYStreamsAndAcceptsInput`, the real-sidecar IDE E2E test. |
| Agent browser request ordering | Each `BrowserManager` constructs one `BrowserRequestQueue`. It tracks a promise tail per session, dispatches that session's actions in order and allows other sessions to proceed independently. Only the current tail removes its entry on settlement. | Success and failure both settle the tracked tail; failures retain the existing reply text and do not poison later requests. Page/window close and manager stop do not cancel queued work. Underlying browser actions own their completion, dialog interruption and timeouts; an action that never settles retains its lane. | [Request owner](../desktop-app/electron/browserRequests.ts), [manager](../desktop-app/electron/browser.ts), `scripts/browser-requests.test.mjs`, native browser smoke. |
| Agent browser reply target | The app constructs one host-event delivery function with explicit host, connection-policy, browser and forwarding dependencies. Each valid browser request captures `Sidecar.bindCurrentProcess()` before dispatch; that invoker retains its owning Sidecar and child object. | Settlement cannot follow connection replacement or a restart within the same Sidecar. A changed child rejects before transport bookkeeping/writes; a current but unavailable child retains normal invoke errors. The existing diagnostic handles failure without retrying elsewhere. The capability owns no worker, timer, queue or subscription; the pending browser continuation retains it until settlement. Browser execution, queues and shutdown timing are unchanged. Stdout source checks prevent retired callbacks from starting new browser work; pipe disposal and wider callback lifetimes remain audit work. | [Delivery](../desktop-app/electron/hostEventDelivery.ts), [transport](../desktop-app/electron/sidecar.ts), `scripts/host-event-delivery.test.mjs`, the real-child restart checks in `e2e/sidecar.spec.ts`, native `hostEventsElectron.spec.ts`. |
| Browser toolbar IPC | One registration per app process owns the toolbar request-ID sequence. Trusted caller checks resolve the current window per call; host and connection dependencies are callbacks so connection replacement remains visible. | Each invocation awaits its existing tool-policy lookup and browser action. The host lookup retains its three-second RPC timeout. Window close does not add cancellation of pending handlers; page/session cleanup and queued browser work retain their existing owners. | [Registration](../desktop-app/electron/browserUiIpc.ts), [channel inventory](IPC-BOUNDARIES.md), `scripts/browser-ipc.test.mjs`, native window recreation/bounds checks. |
| Shell process and resource attribution | `ShellTool` owns its job table and receives its tracker at construction. Public construction retains the shared tracker used by the resources RPC. Each successful spawn registers its root PID before returning; one worker owns `cmd.Wait`, signals residual process-group members, untracks and finalizes the job. The parent closes its log descriptor after spawning. | Foreground yield hands a running job to the background rather than stopping it. Ordinary exit or explicit cancellation releases the waiter. Unix cancellation signals the owned group; Linux also sets the command's parent-death signal. Platform-specific host-exit/descendant guarantees remain under review. | [Construction/wait](../core/internal/tools/shell.go), [spawn/finalize](../core/internal/tools/shell_jobs.go), `shell_procstat_test.go`, `shell_orphan_unix_test.go`, `shell_log_test.go`, `TestStdioRunningJobsAndKill` includes live resource presence/removal. |
| Shell cancellation and completion notices | Cancellation records the logical status and closes the job's `done` channel before signalling the process. The process waiter subsequently sets `logDone` and calls the runtime observer. Notification polling marks one notice reported under the shell lock and only reads output after `logDone`. | Cancellation and foreground auto-yield return without joining the process waiter. Normal foreground completion sees root-process reaping and untracking, but does not await the observer. Observer completion is a stronger test barrier than logical job status; a blocked observer can delay spawn/finalization. | [Cancel/notify paths](../core/internal/tools/shell_jobs.go), `TestJobObserverFinalizesOnce`, `TestJobsAnswerOnlyTheirOwnSession`, tracker completion/cancellation tests. |
| Runtime job monitoring and finalization | `jobBook` serializes each job's observer transitions through a keyed gate, including record I/O and monitor registration. It takes that gate before the short live-map mutex. Different jobs retain separate gates. Notifying/auto jobs own one monitor each, with a captured policy and stopped ticker. Finalization releases its gate with a record snapshot; refresh, waiter and wakeup effects follow outside it. | A foreground handoff racing completion cannot write the same record concurrently or register its monitor after finalization. Tests cancel their jobs before `quiesceMonitors`, which stops/joins monitors, waits up to five seconds for live bookkeeping and joins counted finalizers. This remains test cleanup, not a production admission/shutdown barrier. Completion still depends on observer/filesystem/event operations returning. | [Job book](../core/internal/runtime/jobs.go), [notice policy](../core/internal/runtime/job_watch.go), `TestForegroundJobHandoffAndCompletionLeaveNoLiveMonitor`, `jobs_notice_test.go`, `undo_jobs_test.go`, `wait_job_test.go`. |
| Codex client process/reader | `Start` launches a stdout reader and a separate waiter that owns `cmd.Wait`. Retirement detaches pending calls and subscriptions under the client mutex, closes `Done`, releases calls and closes stdin. | EOF or pipe closure ends the reader; a scanner failure retires the client and signals its process group. Close retires and signals the process without joining these workers. `Done` can precede process reaping; the process retains its two-second `WaitDelay`. | [Client](../core/internal/codex/client.go), `client_lifecycle_test.go`, `client_protocol_test.go`, the existing process/protocol ownership checkpoint in `REFACTORING.md`. |
| Codex stdin writes | The client serializes writes. Each write owns a buffered result channel and one worker; its timer is stopped on return. | The default 20-second timeout retires the client and signals the process. Retirement closes stdin, releasing a real pipe write; the buffered result lets its worker report after the caller returns. A call checks its context after the serialized write returns, so its context does not independently interrupt that write or waiting for its lock. | [Write path](../core/internal/codex/client.go), `TestWriteToAnAppServerThatStoppedReadingFails`, `TestClientCancellationIgnoresLateReplies`. |
| Codex manager startup callers | One per-manager startup token serializes process acquisition; its owner releases it on return. `mu` protects gate creation, the current client, caches and startup generation. The zero Manager lazily acquires the same usable gate. A startup can publish its client only if Close has not advanced its generation. | Queued callers can leave on cancellation or deadline expiry without affecting the independent initializer. The gate remains open across Close, which detaches the current client and invalidates a pending start without cancelling or joining its I/O. A late successful client is retired outside `mu` and its caller receives `ErrClosed`; later calls can start again. Unix regressions gate initialization and cover cancelled waiters, shared startup, late-client retirement and reuse. Full runtime shutdown interleavings remain under review. | [Manager](../core/internal/codex/manager.go), `manager_test.go`, `manager_start_unix_test.go`, `TestManagerBacksOffAfterAFailedStart`, `TestManagerLiveAndCloseDoNotWaitForAStart`. |
| Claude client process/reader | `Start` initializes client maps, subscription and an independent lifetime before launching one stdout reader. The reader drains frames, calls `cmd.Wait`, records errors, kills remaining owned-group children and closes `Done`. | Startup context bounds initialization; the client outlives it. Close cancels the lifetime, closes stdin, waits two seconds, then escalates through terminate and kill. Unlike Codex retirement, Claude `Done` follows process reaping. A stdout holder outside the owned group can still delay the reader; the two-second `WaitDelay` bounds stderr cleanup, not the preceding stdout scan. | [Construction and close](../core/internal/claude/client.go), [reader](../core/internal/claude/client_read.go), `TestClientDrainsFinalOutputBeforeReportingProcessExit`, `TestCloseCancelsControlsReleasesCallsAndReapsTheProcess`, `TestBlockedWriteHonorsCancellation`. |
| Claude control calls and handlers | Each outbound call owns a buffered reply channel registered until return. The reader routes control replies without blocking. Each incoming control request owns a derived context, cancellation entry and callback worker; the worker removes its entry on return. | Call context or client `Done` releases outbound waiters. CLI cancellation and client stop cancel callback contexts. A cancelled callback sends no reply. Callback workers are not joined by Close and must honor their contexts. Subscription wake channels remain open; consumers drain queued events and also watch client `Done`. | [Outbound calls](../core/internal/claude/client_rpc.go), [reader routing](../core/internal/claude/client_read.go), [subscription](../core/internal/claude/subscription.go), `client_lifecycle_test.go`, existing multiple-turn/control and cancelled-send tests. |
| Claude thread reader and adoption | A live thread's active run consumes its queue. An idle watcher consumes background notices or submits a resume turn for assistant output; idle control callbacks wait for that turn to acquire the thread. Callback registration and run release share the thread mutex, preventing registration against a run already being joined. | Release cancels and joins that run's registered callbacks, then wakes the watcher. The watcher exits on client `Done`. An adoption helper waits for its hub result; a failed or cancelled queued adoption closes the CLI and releases waiting controls. Runtime shutdown joins client closes and then waits for each thread's watcher (its `watched` channel closes when `watch` returns), for at most three seconds each and in parallel, logging to stderr if one is still running, so a status sink that is slow to drain cannot hold up host exit. The adoption helper is not joined: it only waits for its hub turn, which turn shutdown has already finished, and then closes a client that is already closed. | [Thread handoff](../core/internal/runtime/claude_thread_turns.go), [connection and shutdown](../core/internal/runtime/claude_thread.go), [turn cleanup](../core/internal/runtime/claude.go), `claude_thread_test.go` covers idle output, an idle question, cancelled queued adoption, a successful following turn and the watcher wait through a real fake-CLI process, plus the bounded wait itself in virtual time. |

The host's `main` creates one terminal hub and constructs one RPC registry
bound to it. Dispatch lookup and handler execution receive that registry
explicitly. The same hub is used by the EOF defer and signal handler; terminal
events still go straight to stdout with backpressure. Independent-registry,
dispatcher-routing and same-ID terminal-input tests cover the binding boundary.
Unix real-stdio tests keep a terminal fixture alive while ignoring PTY hangup,
then check successful host exit and eventual shell disappearance after EOF and
SIGTERM. This preserves the existing group-kill policy and unjoined terminal
close behavior; it does not make host exit a terminal-reader completion barrier.

The stream extraction preserves existing cancellation/wait ordering. Its
buffered result prevents a producer from blocking while reporting completion
after an early plain-round return. Cancellation still depends on the provider
honoring its context or done channel; this refactor adds no forced timeout or
extra join. The normal and race-enabled agent suites passed at this checkpoint.

The LSP manager owns stop completion even after a broken or idle server leaves
its active map. Each removal registers cleanup under the manager mutex; Close
closes server admission under that same mutex, registers remaining servers and
waits for all registered stops before joining warm-ups. This prevents removed
servers from escaping shutdown's wait. Deterministic tests hold the server's
exit signal open after transport closure and verify that three concurrent
Close callers wait, for both removal paths. These tests model exit completion;
the existing fake-process tests cover idle termination and warm-up/close races.
The server's shutdown request, exit notification and kill timeouts are unchanged.
Each stop now also joins initialization through the existing `ready` channel
after process exit. The process waiter closes the connection before publishing
`exited`, releasing initialization's pending RPC; `ready` closes after its context
cleanup and result publication. This covers active servers and tracked broken/
idle removals, including concurrent Close callers. Deterministic cases hold
initialization completion after exit, and a local process fixture leaves
initialize unanswered while accepting shutdown. Close returns with its pending
call removed. No additional worker or timeout is introduced. Transport worker
joining is described below.
See [`manager.go`](../core/internal/lsp/manager.go).

The manager also owns one idle reaper and its one-minute ticker. Construction
initializes a completion channel before launching the worker; the worker closes
it after deferred ticker cleanup. Close retains cancellation, admission sealing,
registered-stop joining and warm-up joining, then waits for that completion.
Repeated and concurrent Close callers share the same signal. Virtual-time checks
cover immediate close, an idle worker and a completed tick. A held cleanup on an
actual reaper tick checks the exact one-minute cadence, cancellation/sealing before
joining and three concurrent Close callers. No worker, timer or interval was added.

Successful replacement of an exited server also registers its old instance in
the manager's stop group before overwriting the project key. Initialization
and transport cleanup can outlast process exit; those resources remain owned
while the replacement serves diagnostics, and concurrent Close callers join
both generations. Retirement reuses the asynchronous registered-stop helper.
A failed spawn or active cooldown keeps the old map entry and its existing
status/error behavior. A regression holds old initialization completion while
a real local replacement diagnoses a document, then verifies three Close
callers wait after the replacement process exits. Separate characterizations
pin failed-start ownership, cooldown errors and the prior status projection.

Language-server failure reports carry the specific server whose readiness
operation failed. Under the manager mutex, `markBroken` checks that this object
still owns its project key before recording cooldown, removing it or registering
cleanup. A report from an exited/replaced or already removed server cannot stop
the replacement, rewrite an existing cooldown or repopulate a closed manager.
Current-owner failure cleanup retains the same asynchronous stop and Close join.
A local fixture test stops one process, starts its replacement, delivers the
late report and verifies successful diagnostics through the replacement. Other
tests cover absent, cached and closed state without launching processes.

Diagnosis captures the readiness context's error before calling its own cancel
function. An actual initialization error therefore reaches owner-checked failure
cleanup and the existing cooldown, while caller cancellation, a parent deadline
or the readiness deadline leaves the pending server available for another call.
The wait context is still released immediately. A local process regression
checks failed initialization removal and cooldown lookup; virtual-time cases
check the three interrupted-wait paths without delaying the test run.

Each LSP connection initializes a one-slot write gate before starting its
reader. RPC calls wait for admission with their caller context and the
connection's closed signal; cancellation removes their pending entry without
writing a frame or retiring another writer. The gate itself stays open, and
every admitted send releases its slot on return. Notifications and server
replies retain an independent background send lifetime. Once admitted, a frame
keeps the existing write-completion/stall bound rather than being abandoned on
caller cancellation. Pipe tests hold one active write, cancel a queued call and
then complete another RPC; a virtual-time case checks active-frame completion.
No worker or timeout was added.

The connection registers its reader before launch and each write helper under
the same mutex that closes write admission. Server stop waits for those workers
after process exit has closed the pipes and initialization has finished. Closing
the connection still only signals pending calls; it does not join from within
the reader or attempt to interrupt arbitrary caller-supplied I/O. The separate
wait requires the owning process pipes to be closed and callbacks to return.
Production callbacks remain the server's notification/configuration handlers.
A stalled send retains its existing return bound even while its helper is still
unwinding; server cleanup now joins that helper. Six virtual-time regressions
hold either a reader callback or timed-out writer after simulated process exit,
and check that three concurrent Close callers wait across active, broken and
idle removal paths. No transport worker or timeout was added.

The MCP manager registers configuration replacement/removal cleanup under its
mutex before dropping old server entries. Close seals that registration path,
registers current servers and waits for all removals, including for concurrent
Close callers. Reconciliation still performs cleanup asynchronously. Controlled
transport tests cover deletion and replacement while cleanup is blocked; a
real-stdio host test covers replacement, filtered-tool readiness, removal,
saved configuration and successful process shutdown using a local model fixture.
Connection attempts also register under that mutex before launch. Close seals
admission, cancels the manager and joins connection resource work, including
cleanup before a client has been installed on a server entry. That work finishes
before status delivery, so a status callback can wait for Close without joining
itself. The outer worker still cancels its startup context and closes readiness
after the callback, preserving their existing ordering. A real HTTP test holds
session deletion after a cancelled initial listing and checks three Close
callers; additional tests cover late-start refusal and callback reentry.
Restart registers cleanup during its runnable-server lookup, before reset can
detach the old client. The manager's closing-work group covers both restart
and removal cleanup. Reset releases that accounting before ensure publishes
starting status, so notification callbacks can still wait for Close. A
deterministic held-close test checks three concurrent shutdown callers, and a
real HTTP callback test guards against counting notification delivery itself.
Tool-list refreshes register their resource work under the same closed gate as
connection setup. Close joins admitted refresh work even if a transport send is
still returning after closure. Refresh completion precedes status delivery;
the existing context cancellation remains after that delivery. The client
already runs tools-changed callbacks asynchronously, so the manager uses that
worker directly instead of launching a second one. A held-send test checks
three shutdown callers, a batched HTTP test proves a blocked callback cannot
hold up a reply, and a callback-close test covers the status boundary.
Each connection watcher belongs to one client's Done signal. It waits for
retirement, then records a failure only if both the generation and client
identity are still current. Deterministic tests verify the wait, both stale
guards, one current failure event and a failure callback that closes the
manager. Client retirement is not a process-reaping barrier. Watch workers and
external callback completion remain outside the manager's join boundary.
In particular, the watcher's failure callback can synchronously call Close.
Joining the entire watcher would make that callback wait for itself; any future
watch accounting must finish before status delivery, as connection and refresh
resource accounting already do. The callback-close and stale-client tests remain
part of the MCP suite; this constraint was retained during the encoding review.
Transport cleanup retains its existing process-exit timeouts. Once a stdio
leader has been reaped, Close now also joins the waiter's process-group
cleanup, as described below.
See [`manager.go`](../core/internal/mcp/manager.go), connection lifecycle in
[`server_connection.go`](../core/internal/mcp/server_connection.go) and tool
queries/status in [`server.go`](../core/internal/mcp/server.go).

MCP reply dispatch releases the pending-map mutex before delivering to a
call's one-slot channel. It now leaves the first queued reply intact and
ignores another reply when that slot is full, so a duplicate cannot strand
the transport reader. This also matters for HTTP response batches: send
dispatches the entire batch before the request caller starts draining its
reply. Tests cover a following notification, numeric/string ID aliases and a
real duplicate-containing HTTP batch. Pending-entry cleanup, cancellation,
reply channels and client retirement retain their existing owners.
See [`client_rpc.go`](../core/internal/mcp/client_rpc.go).

MCP stdio distinguishes leader exit from the waiter's subsequent cleanup.
After observing exit, Close waits for the existing stderr grace (at most
300 ms), process-group kill attempt and stdin closure. A separate completion
signal is released before failure delivery. The one-, two- and two-second
exit grace periods are unchanged; if the leader never reports exit, Close
still returns nil after those periods, without guaranteeing cleanup completion.
Readers and their callbacks are not joined: a real-process test verifies that
a stderr callback can itself close the transport. Deterministic tests cover
pending cleanup after leader exit and the unchanged five-second exit limit.
This does not prove descendant reaping, force blocked callbacks to return or
change the platform-specific signaling policy.
See [`stdio.go`](../core/internal/mcp/stdio.go).

Codex history projection supplies an explicit discard function to `codexRun`.
It no longer creates a buffered UI-event channel, a drain goroutine or a
completion channel for each stored turn. Live turns supply a blocking send to
their existing output channel; `send` still stamps the owning session first.
Deterministic tests cover 400 stored tool results and live channel backpressure.

`TestOpenSessionRefreshLifetime` exercises an actual linked-session refresh
against a fake Codex process that acknowledges a history request but withholds
its reply. Runtime cancellation releases the captured refresh worker while the
shared client remains live; full shutdown also retires that client. The test
joins the worker separately and checks that history, checkpoints and refresh
notifications are unchanged, with no model turn started. A second regression
holds either the undo lock or persistence gate after the remote reads finish,
then cancels the runtime or shuts it down. Codex sync now checks runtime
cancellation inside that gate before recovery, history replacement or checkpoint
writes. Releasing the lock after cancellation leaves history/checkpoints/events
untouched. The read timeout and lock order are unchanged; only the runtime's
cancellation is checked at the commit boundary. These tests do not make
shutdown a join barrier for all refreshes, interrupt a held lock or filesystem
operation, or abort a commit already past that boundary.

Claude file refreshes also check runtime cancellation inside the persistence
gate, before reloading or mutating local history. Four regressions hold that
gate across cancellation or shutdown and verify history, missing/existing
checkpoints and refresh events are preserved. They join the captured worker
before fixture cleanup. A Unix real-stdio test replaces the external fixture
with a FIFO: a connected writer proves the read started, and withholding EOF
keeps it unfinished. After stdin closes, a stopped native turn proves runtime
cancellation has occurred; only then does the test release EOF. The pending
sync returns cancellation, saved history/checkpoint stay unchanged and the host
exits successfully. A temporary compiler overlay of the old source reproduced
the late writes in this same E2E. File reads and commits already past the gate's
cancellation check still retain their original lifetimes.

Opening a linked chat after runtime cancellation still returns its cached
session and history, but no longer registers a new background refresh. Two
held-gate regressions cover direct cancellation and full shutdown; holding the
gate makes any incorrectly admitted worker remain visible until inspection.
A virtual-time owner test verifies refused work is neither run nor awaited and
that a refused caller does not poison later admission with a live context.
The runtime supplies `sideCtx`, so an individual open/delete request does not
own or cancel the refresh. Work admitted before cancellation retains its
existing reader, coalescing, deletion-wait and completion behavior.

Codex deep-status, model, skill and saved-thread lookups now derive their
existing contexts from the runtime metadata context. Status/models retain
45-second limits, skills 30 seconds and thread listing 60 seconds. Fake-CLI
regressions first showed both startup and established-client RPC reads
surviving runtime cancellation. Eight cases verify cancellation releases those
callers, a stalled startup does not install a client, and cancelling an
established metadata read preserves the shared client's identity and usability.
Successful lookup and race checks pass. Real-stdio shutdown tests cover pending status, thinking,
skills and thread-list requests, their existing response shapes and successful
host exit. The fake starts no model turn. Cached model behavior and Manager.Close's reusable-reset
semantics are unchanged; this does not add a startup join or prove every
successful-start/Close interleaving. Import/delete/rewind mutations and the
deliberately independent interrupt contexts remain separate review items.
See [`codex.go`](../core/internal/runtime/codex.go),
[`codex_skills.go`](../core/internal/runtime/codex_skills.go),
[`codex_import.go`](../core/internal/runtime/codex_import.go) and
[`codex_metadata_test.go`](../core/internal/runtime/codex_metadata_test.go).

Claude sign-in metadata uses `claude.AuthStatus` to own its one-shot command.
The runtime still supplies its metadata context with the existing 45-second
deadline. Cancellation now uses Claude's platform process helpers: Unix
launches a separate process group and cancels that group, while Windows
retains the helper's single-process termination policy. Output's pipe drain
is bounded to two seconds, matching the existing Claude client bound. A Unix
regression first reproduced a child retaining stdout after its leader was
cancelled; cleanup releases the child even against the old implementation.
A real-stdio E2E verifies a pending claudeStatus request completes and the host
exits successfully after stdin EOF. Cancelled status keeps its existing
sign-in error. Direct status requests belong to their callers; scheduled
warm-ups are tracked separately below. Cancellation does not guarantee reaping
of separately detached descendants.
See [`auth.go`](../core/internal/claude/auth.go) and
[`claude_catalog.go`](../core/internal/runtime/claude_catalog.go).

Claude's catalog owns the status cache and per-folder command caches. A cold
cache loads on its caller and serializes successful first acquisition; an old
value is returned immediately while one refresh runs in the background.
Failures are not cached, and a failed refresh drops the old value. The cache
worker owns updating its value/refresh flag; its supplied loader owns CLI
resources and the runtime-derived 45-second context. The refresh goroutine is
admitted through the same `claudeWarmups` owner (the cache's `background`
runner), so shutdown cancels and joins it; a refusal after shutdown leaves the
old value served and starts no load. `WarmClaude` submits a
background caller to that owner. Registration and
admission closure share a mutex; the worker's deferred completion releases its
wait group. Runtime shutdown cancels metadata and runs its existing bounded
hub shutdown before sealing and joining these callers, then closes the
remaining integrations. Concurrent close callers all wait for completion,
and late/cancelled starts are refused.
The owner's lock is held only for admission and closure; loaders retain the
cache's existing first-load serialization.
Direct (non-refresh) metadata requests are outside this join.

Controlled-work tests cover delayed cleanup after cancellation, three close
callers, admission/close races, late starts and independent runtime owners.
An isolated full-runtime test verifies that the hub stops its active turn
while warm-up cleanup is still blocked, and explicitly closes
its search-index handle so the bubble also releases database/sql's worker.
Real-stdio E2E reopens a Claude session, stalls its auth warm-up, closes stdin
and checks successful host exit with the auth leader already reaped. The
shared fixture also retains the foreground status response check. Existing
cache policies, loader deadlines and CLI shutdown grace periods are unchanged.
See [`claude_warmup.go`](../core/internal/runtime/claude_warmup.go).

Catalog state, TTLs, loaders and the warm-up entry point share
`runtime/claude_catalog.go`; the worker owner is separate as described above.
The existing zero-value caches, command keys and load/refresh ordering remain.
Virtual-time tests cover the exact expiry boundary, eight stale readers sharing one
blocked refresh, successful publication and failed-refresh invalidation.
Fake-CLI tests cover sign-in/model fields, command metadata, per-folder caches,
the empty-folder fallback and uncached failure retries. Real-stdio E2E covers
the metadata/effort RPCs and confirms they emit no turn events.

Claude startup now refuses an already-cancelled or expired initialization
context after executable/workspace validation and before creating pipes or
starting a process. It retains the existing wrapped initialization error.
An initialized client still owns an independent lifetime: cancelling the
initialization context does not stop a later turn on that client. Invalid-image
regressions observe attempted execution without a child/marker scheduling race;
runtime tests preserve cached status after cancellation while refusing a cold
command launch. The guard does not make cancellation atomic with process
creation or join stale-cache refresh workers.
See [`stalecache.go`](../core/internal/runtime/stalecache.go),
[`client.go`](../core/internal/claude/client.go) and
[`claude_catalog_test.go`](../core/internal/runtime/claude_catalog_test.go).

Immutable-tree comparison caching and prefetch live in `tree_compare.go`.
Prefetch belongs to the request that asks for a change list. It passes that
request context to each comparison, limits active workers to four,
deduplicates tree pairs, skips identical/cached pairs and joins its local wait
group before returning. Its input needs only a repository directory and
Compare; production supplies snapshot.Repo. Controlled-source tests cover the
worker limit, exact request-context forwarding, cancellation followed by a
blocked completion, retained joins, nil-result cache hits and failed-prefetch
retries on demand. They also pass under the race detector. Three temporary
compiler overlays verify that broken limits, joins and cancellation fail the
intended assertions and still clean up normally. Existing real-Git tests cover
counts/caching; a real-stdio E2E covers change lists, diff, undo and recovery.
The 512-entry whole-cache eviction policy and shared result slices are
unchanged. Live working-tree snapshot caching stays in changes.go because it
tracks active tool edits and its own two-second TTL.
See [`tree_compare.go`](../core/internal/runtime/tree_compare.go),
[`changes.go`](../core/internal/runtime/changes.go) and
[`tree_compare_test.go`](../core/internal/runtime/tree_compare_test.go).

Codex command-card repair is scheduled at most once per linked session in a
process, when its history is read. Its RPC uses the runtime's metadata context
with the existing 45-second timeout, so cancellation releases an in-flight read without
retiring the shared client. A cancelled or failed read leaves saved cards
unchanged and emits no refresh. The regression test withholds a fake CLI's
reply, cancels the runtime and joins the repair before fixture cleanup.
Shutdown does not explicitly join repair workers; session/file operations and
serialized client writes retain their existing completion constraints.
Scheduling and repair persistence live together in
[`codex_repair.go`](../core/internal/runtime/codex_repair.go).

The app owns one [`CoreHost`](../desktop-app/electron/coreHost.ts), which retains
the initial stopped Sidecar, selected connection, active host, optional candidate
and serialized switch queue. Main explicitly starts the initial host except in
browser-only smoke mode. Window recreation does not replace this owner. Queued
settings are validated copies, and a later switch cannot create its candidate
until the previous handoff or cleanup finishes. A failed candidate stop retains
its reference; another switch must retire it before creating a replacement.

Close seals admission synchronously and publishes one shared completion before
calling host stop methods, including callbacks that reenter close. It stops the
active host and any candidate, then joins the captured queue. Queued operations
fail before construction, and an in-flight handoff rechecks closure before
activation. Each stop settles before cleanup errors are reported. The owner adds
no worker or timer; Sidecar still owns subprocess exits and bounded stops. The
saved selection retains the existing pre-retirement write/rename ordering, so
shutdown does not roll it back when activation is aborted. Twelve controlled
unit cases cover overlap, success/error ordering, cleanup failures and shutdown
interleavings. Native Electron checks use two concurrent local switches, verify
the superseded candidate PID exited, check saved settings and ping the survivor
before recreating the window.

Sidecar envelope decoding owns no process, pending call, timer or subscription.
`decodeHostLine` classifies data; `Sidecar` retains dispatch, pending-call timer
cleanup and subprocess/restart ownership. `LineSplitter` retains byte framing
and overflow handling. Moving the host wire declarations does not alter event
or notification lifetimes; callback and ID-conversion errors retain their
existing propagation.
Each Sidecar stop call owns temporary exit/error listeners and a hard-kill
timer, all removed when that stop finishes. A failed spawn has no PID and
does not emit exit, so stop now also finishes on that spawn error. Errors
from a process with a PID still leave stop waiting for exit. A real Node
subprocess regression covers three simultaneous stops issued before a
missing-binary error; the existing sidecar suite covers normal shutdown,
restart/backoff, pending calls and deadlines.

Stdout chunks belong to the child that installed their listener. Retired-child
callbacks are ignored before buffering; per-line and overflow guards also
cover replacement during a synchronous event callback. Tests replay delayed
data on actual fixture streams after a real restart and replace a child while
one multi-line chunk is draining. The replacement's pending call remains open
until its own reply arrives, and its events still flow normally. These checks
do not close inherited pipes, join descendants or change stop grace periods.

Desktop pushes select their target at the existing call site. The shared
`sendDesktopEvent` adapter retains no window, event or subscription. Host stream
batching remains owned by `HostEventBuffer`; preload retains its existing
subscription and unsubscribe ownership. Native resize delivery/detachment is
tested before and after macOS window recreation. Missing targets are dropped,
while send failures retain each caller's existing handling.

Transcript follow intent belongs to one page-owned
[`TranscriptFollow`](../desktop-app/src/features/transcriptFollow.ts). It receives
frame scheduling and a change callback, and starts no work during construction.
Qualifying wheel/touch inputs retain their event cancellation state until one
coalesced animation-frame callback commits intent. The `following` read also
guards an older queued pin before that callback runs. Explicit pin/unpin clears
pending events, so navigation or a newer reader decision supersedes old input.
The callback clears its pending state before notifying the view; events are not
retained after settlement. The renderer page owns frame lifetime. The controller
registers no DOM listener, observer, timer or worker; the existing view still owns
geometry, nested-scroll checks, its resize observer and tail-paint scheduling.

The app-lifetime VoiceManager owns one utility worker, the serialized start
queue, a 30-second pending-load timer and a five-minute warm-model idle timer.
Unload/dispose detach the child before requesting shutdown and killing it.
Messages check child identity, as exit events already did, so queued events
from a retired worker cannot settle a replacement load, stop its stream or
rearm timers after disposal. Current-child messages also pass the event
field validator before lifecycle changes or subscriber delivery. Invalid kinds
and wrongly typed optional fields cannot settle a load, stop a take or schedule
idle cleanup. Valid optional/extension fields and packet identity are retained.
A load timeout also marks its child unusable,
stops forwarding audio and suppresses its late messages. Without a retry, the
existing five-minute idle deadline still owns cleanup; a retry retires that
child before forking a replacement. Shared retirement clears ownership before
shutdown/kill. Controlled-worker tests cover cold/warm timeout and stale
ready/error delivery during retry, alongside current-worker events, audio
bounds, healthy warm reuse and idle cleanup.
The native voice E2E loads the bundled WASM model, sends synthetic
silence through preload/main IPC, stops/cancels, checks warm PID reuse and
observes the worker gone after app quit. It does not test microphone capture
or recognition accuracy. Dispose still requests termination without joining
exit. Non-timeout stream/event correlation remains a separate audit item.
See [`voice.ts`](../desktop-app/electron/voice.ts).

The utility worker owns each transcription stream and keeps its model warm
between takes. Stop detaches the active stream before the binding's synchronous
final flush, preserving final-line callbacks before the completion event. A
failed flush now explicitly attempts to close that detached stream before
forwarding the original error. Secondary close failures use the existing worker
diagnostic and cannot replace the flush error. A close error after a successful
flush retains its original error path. Neither failure emits `stopped`. Five
worker-source tests use an isolated Node thread, the unchanged worker module
and a controlled binding; the fixture joins its thread before removing temporary
files. They cover both failure paths, successful ordering, fresh line indexes,
warm reuse and existing cancel/replacement/shutdown cleanup. These tests do not
simulate speech recognition or establish a per-take event-correlation guarantee.

Worker event validation lives in
[`voiceEvents.ts`](../desktop-app/electron/voiceEvents.ts); it owns no resource,
timer or state. Controlled-worker regressions cover malformed messages during
loading and recording, valid falsy/undefined/extension fields and unchanged
error fallbacks. The same tests retain worker retirement, timeout/retry and
warm-reuse coverage.
Local model discovery and metadata validation are in
[`voiceModels.ts`](../desktop-app/electron/voiceModels.ts). Its only export
reads the supplied roots synchronously and returns fresh metadata; it retains
no resource or cache between calls. Root selection and model resolution remain
with VoiceManager, so the extraction changes no worker or timer lifetime.

Each agent browser guest owns one synchronous prompt listener through its
`WebContents`. The listener resolves current page activity at delivery time;
that activity owns the pending dialog and releases it on answer or close.
`BrowserManager.dropPage` closes activity before destroying the view. The
registration adds no global IPC listener, worker or timer. Node tests cover
duplicate/queued answers and close; the native browser smoke covers iframe
capability isolation, top-level dismissal and closing/reopening a session with
a pending prompt. `srcdoc` iframe prompt injection remains an existing native
limitation, as recorded in the [IPC inventory](IPC-BOUNDARIES.md).

The browser manager's per-page `picks` map owns each active page evaluation
and its unique cancellation event. The standalone
[`browserPicker.ts`](../desktop-app/electron/browserPicker.ts) callback owns
the overlay nodes and pointer/click/cancel/Escape listeners in the web page.
Its finish path removes those nodes/listeners before resolving. Manager
cleanup removes the active pick in `finally`, retaining annotation work after
a successful selection. Cancellation keeps the existing five-second setup
wait and subsequent callback wait; it adds no overall timeout. Native smoke
checks cover immediate cancellation, Escape, selection without activating the
page control, annotation editing and cancellation followed by reuse.

Recovered job records belong to their session directory. A live job suppresses
an unfinished saved record only when both its ID and directory match, so IDs
reused in another session cannot hide undo blockers. Tests cover legacy owner
metadata and the runtime preview/refusal path. Record I/O locking and orphan
termination policy remain separate review items.

A session-search index connection owns its local `*sql.DB` until both ping and
schema initialization succeed. Schema failure closes that pool before `Open`
deletes the failed cache and retries, so repair cannot overwrite the only
reference to an open pool. The private schema initializer receives the concrete
database explicitly. Isolated virtual-time tests cover reset/version failures
and successful public cache repair; their bubbles also require database/sql's
opener goroutines to exit after cleanup. A real-stdio host test repairs a seeded
invalid schema, searches saved history through the native tool loop and verifies
the result still comes from FTS. This changes constructor failure cleanup, not
the runtime's disposal boundary. See
[`index.go`](../core/internal/sessionindex/index.go), `lifecycle_test.go` and
`cmd/agent-host/session_search_stdio_test.go`.

Refresh admission now uses one lazily initialized channel per index, separate
from the database mutex. Waiting callers observe cancellation/deadlines, and an
admitted caller rechecks its context before filesystem access. The owner releases
its slot on every return; cancellation neither closes the channel nor retires
another refresh. Once initialization preserves zero-value index behavior without
waiting on a database operation. The scan, SQL transactions and per-operation
context handling after admission retain their existing paths. There is no new
worker, timer or forced interruption of filesystem I/O. Controlled tests cover
held refresh admission, a held database mutex, interrupted source reads, unchanged
rows on cancellation and a successful following refresh.

`ShutdownTurns` continues to leave the runtime's successful index acquisition
open. Host EOF handling calls it before draining admitted RPCs, so closing the
pool there could replace FTS results with the scan fallback. A runtime
characterization adds a saved message after turn shutdown and verifies fresh
recall still reports `source: fts`. The local freshness/concurrency fixtures stop
their runtimes and close their indexes after searches finish.

The final owner is the host's EOF path. `dispatcher.close` now reports whether
every admitted request finished within its 10-second grace (a repeated close
reports the same without waiting). Only then does `main` call
`AgentRuntime.ReleaseSessionIndex`, which closes the index; a close error is
logged and recorded in the global error log. After a timed-out drain nothing is
closed, so a still-running search keeps seeing FTS and process exit releases the
pool. Searches that start after the release fall back to scanning, and a second
release is a no-op (`Index.Close` is idempotent and serializes behind in-flight
SQL). Grace periods, the order of turn shutdown and drain, and notice flushing
are unchanged. The signal path still exits the process directly after turn
shutdown and does not release the index explicitly. Tests cover the drain
report (idle, busy, repeated), release idempotence with scan fallback, and the
existing real-stdio FTS flow.

Each live Codex thread runs a `watch` goroutine that drains idle messages and
ends when its subscription is closed or its client finishes. `codexThreadsClose`
closes the subscriptions and now returns the threads it closed; `ShutdownTurns`
closes the Codex clients and then waits for each thread's `watched` channel (it
closes when `watch` returns) for at most three seconds in total, logging to stderr
for one that is still running. The wait is after the client close because a watcher
with queued work only stops then, and it is bounded for the same reason as the
Claude one: a status sink that cannot drain must not hold up host exit. The
adoption helper is not joined: it waits for its hub turn, which turn shutdown has
already finished. `TestShutdownWaitsForCodexThreadWatchers` runs a real fake-app-server
thread and requires the channel to be closed when `ShutdownTurns` returns.

The preceding [MCP and LSP checkpoints](REFACTORING.md) record their transport,
process and timeout ownership and the checks performed there.

Terminal output and reaping now live in
[`terminal_output.go`](../core/cmd/agent-host/terminal_output.go), reached by the
same single goroutine started after hub publication. The reader uses its
published `terminalProcess` for session identity, PTY and command instead of
capturing those values separately. Buffer size, base64 encoding, direct output
backpressure, descriptor close, process wait, entry removal and exit-event order
are unchanged. Real-PTY characterizations cover successful and nonzero natural
exits with NUL and non-UTF-8 output, checking complete data delivery, process
reaping and hub removal before the exit event. Existing close/start races and
blocked-output cleanup retain their separate coverage and limitations.

The final runtime storage boundary also remains open: the host's bounded RPC
drain and turn shutdown can return before all users finish. A database close
immediately afterward would need either stronger quiescence evidence or a change
to that established bounded-wait contract. This review retains the index's current
lifetime rather than prematurely closing it at turn shutdown or drain timeout.

## Remaining review

Continue from the owning method, its callers and its completion path. A
bounded wait proves the caller can return; it does not prove the worker exited.

Shared linked-history dispatch and background result delivery live in
`runtime/session_sync.go`; the worker/coalescing owner remains
`session_open_sync.go`. Claude projection and reconciliation now live in
`claude_sync.go`. These declaration moves preserve the resource boundaries
and outstanding shutdown limitations recorded above.

| Area | Source paths and questions still to resolve |
| --- | --- |
| Integrations | Codex thread watchers are now waited for at shutdown (below). Continue Codex interrupt helpers and warm-up workers, and the adoption helper. Cover queued caller/Close and full runtime shutdown interleavings beyond queued cancellation, plus startup/removal races and late adoption completion. Claude handoff tests cover successful and cancelled queued continuations; watcher/helper joins, callback cooperation and inherited stdout remain limitations recorded above. Discovery filesystem reads still rely on the OS returning. |
| Runtime background work | Continue open-sync start/cancel interleavings and worker joining, Claude file I/O and commits already in progress during shutdown. Both linked-agent refresh paths recheck runtime cancellation inside their persistence gate; Codex also retains its preceding undo lock. Shutdown still returns while an open-sync worker is waiting on a held gate, and does not interrupt locks or file I/O. Preserve that contract when reviewing joins. Continue import/repair work, stale-cache refresh and live-tree snapshot locking. Comparison prefetch's bounded workers, cancellation propagation and join are covered. Claude scheduled warm-ups and stale-cache refreshes are admitted and joined by one owner. Provider catalog work must preserve the user's OpenCode Go/OpenRouter exclusion. |
| Runtime storage | The index opened by `runtime/memory.go` is released by the host after a completed request drain (see above). Remaining: the signal path releases it only through process exit, and a timed-out drain leaves it to process exit. Indexed recall after turn shutdown stays characterized; refresh admission observes cancellation. |
| Shell jobs | Continue observer-blocking, orphan-record write and host-termination coverage across supported platforms. The concurrent handoff/finish regression now checks persisted completion and monitor exit. Preserve logical cancellation preceding finalization, process-group policy and the current test-only monitor quiesce contract. |
| Interactive terminals | Continue interactive job-control/process-group and other startup/close interleavings. Capacity tests cover held-start admission, failed-launch release and successful publication without double-counting. A held real-PTY launch proves late publication is retired after close-all, and fresh starts afterward remain allowed. Unix process tests cover same-group children and blocked output callbacks; they do not establish every platform's termination behavior. Keep direct output backpressure and the current unjoined close policy. |
| MCP/LSP shutdown edges | Continue successful connection-install/removal races and callback lifetimes. Registered MCP restart/removal cleanup, connection/tool-refresh resource work, LSP stops (including initialization and transport workers) and the LSP reaper are joined. MCP watch workers and external callback completion still need coverage. |
| Host shutdown | EOF dispatcher cleanup includes admitted stop helpers and its completion waiter is covered through post-timeout release. Continue signal-path accounting, concurrent close/dispatch edges beyond session stops and blocked stdout, including output before the grace wait begins. Preserve established grace periods, repeated-close behavior and response ordering. |
| Electron and renderer | Continue timers, subscriptions, native views and Sidecar pipe/restart lifetimes beyond the serialized CoreHost handoff and shutdown checks above. Voice worker identity, event-field validation and timeout/retry isolation are covered; review non-timeout stream/event correlation and exit joining separately. Preserve app-lifetime work across macOS window recreation. |

This map is evidence for the inspected paths. The full concurrency and resource
audit remains open until the outstanding paths have been traced and verified.
