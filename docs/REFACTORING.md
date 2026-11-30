# Behavior-preserving refactoring

The goal is a codebase whose boundaries, dependencies, failure handling and
resource ownership are easy to follow. There is no source-line reduction target.
Existing features, UI, public APIs, JSONL/IPC contracts and persisted formats must
remain compatible. If a change cannot be verified safely, retain the implementation.

## Current architecture and verification

- The Go entry point and RPC table live in `core/cmd/agent-host/`. The runtime
  coordinates sessions, turns and integrations; `agent/` owns the model/tool loop.
  Storage, inference, permissions and external-agent adapters have separate packages.
- Electron main owns the sidecar, native surfaces and OS capabilities. Preload
  exposes the desktop API; the renderer uses `src/core/api.ts` and feature modules.
  The renderer uses vanilla TypeScript and DOM operations, not React.
- The host wire format remains one JSON object per line over stdio. The method
  registration test checks the table against `desktop-app/PROTOCOL.md`.
- `make fmt` runs Go formatting and Prettier; `make lint` runs Go lint/dead-code
  checks and ESLint/knip/Prettier. `make test` runs Go tests, TypeScript checking,
  desktop unit tests, build-helper tests, Electron compilation and Playwright.
  Dependency installation must retain the approved internal registries.

Desktop Prettier intentionally excludes Markdown. Earlier references below to
documentation format checks record successful command exits; those commands
did not establish Prettier compliance for the ignored documents. Documentation
changes are reviewed separately, with `git diff --check` checking whitespace.

## Incremental work

### Desktop bridge contracts

The preload's exposed object previously had no compiler relationship to the
renderer interface, and voice messages had duplicate declarations. Shared
declaration-only modules now define those contracts without importing either
process's implementation. Preload uses `satisfies PaladinBridge` so incompatible
capability changes fail type checking. The renderer retains its existing voice
type exports; no runtime API or optional capability is changed.

Preload unit tests characterize channel names, argument forwarding, return
values, main-frame-only exposure and subscription cleanup. They run the actual
preload source in an isolated VM with a fake Electron transport. Existing
renderer and native Electron tests remain necessary to verify integration.

Renderer lint now rejects static imports/re-exports of Node built-ins and
Electron implementation modules, including type imports from implementation
files. Shared `contracts/` declarations remain available to both processes.
Unit tests verify this against the effective ESLint configuration and confirm
the restriction does not apply to main or preload. This is a development guard,
not a substitute for Electron's sandbox or runtime IPC validation.

The three modified runtime modules emitted identical JavaScript to `9076fec`
with comments removed during this refactor. This supports the compatibility
claim for the declaration move; it does not prove the entire application secure.

Verification for this checkpoint:

- Six Node unit tests passed, covering the preload and renderer import rules.
- Fourteen focused Playwright checks passed, including voice interaction,
  main-window/guest policies and two native Electron layout tests.
- TypeScript, ESLint, Prettier, Electron compilation, the renderer production
  build and both packaging-helper tests passed.
- At this checkpoint, full frontend lint failed because the pre-existing, untracked
  `src/ui/composerSuggestions.ts` is unused. That earlier reduction artifact
  was not adopted, deleted or exempted from the lint rules. It was later
  archived unchanged outside the source tree, as recorded below.
- At this first checkpoint, the full Go and Playwright suites had not been
  rerun. The combined verification below supersedes that limitation.

### Codex process and protocol ownership

`Client` now initializes its maps, channels and transport bounds through one
private constructor. The 64 MiB input-line bound and 20-second write timeout
are unchanged, but belong to the client instead of mutable package variables.
Lifecycle tests can exercise a smaller limit without changing another client.
The process fixture now owns both stopping and reaping its child.

Executable discovery is in `binary.go`; subscription buffering is in
`subscription.go`. `manager.go` owns process availability, start backoff and
status/model caching. Model decoding, thread request construction, goals and
permissive JSON field access live in `models.go`, `thread_requests.go`,
`goals.go` and `payload.go`. All nine extracted declaration blocks match the
previous implementations exactly, including executable search precedence,
request fields, fallback decoding and error strings.

The additional protocol tests use in-memory pipes rather than a real Codex
account. They cover out-of-order responses, cancellation followed by a late
response, RPC errors, thread routing, refusal of unowned requests, pending-call
release and draining queued messages on closure. Queue tests cover retained
turn boundaries and coalesced, nonblocking wakeups. Existing API signatures,
handshake behavior and runtime subscription ownership are preserved.

Ownership traced in this checkpoint:

| Resource | Owner and termination |
| --- | --- |
| Codex process | `Start` creates it; its waiter owns `cmd.Wait`. Client close or a failed transport retires it; `Done` signals retirement and can precede reaping. |
| Stdout reader | Started once by `Start`; exits on EOF or read failure. Oversized lines retire the client and stop its process. |
| Stdin write goroutine | Owned by one serialized write. Retirement closes stdin to release a blocked write; its buffered result channel lets it exit after a timeout. |
| Thread subscription | Registered on the client and consumed by the runtime's `codexThread`. Client retirement/session shutdown closes it. Queued events drain before consumers see closure. |
| Subscription wake channel | Remains open because a final push can race with closure; the guarded closed flag ends consumption. Peek/pop preserves a self-started turn until the runtime adopts it. |
| Hub turn | The hub owns its cancellation function and running wait group. The turn context intentionally outlives its submission request. `drive` closes and joins the chunk forwarder before finishing. |

The Codex package passed five race-detector repetitions after the client-limit
change. The affected runtime's Codex integration tests and the adapter tests
also passed. After all extractions, a final race check of the Codex package and
adapter passed. These checks do not prove every runtime lifecycle.

The broader lifecycle review is still open. In particular, callback delivery
and event sinks need an ownership review beyond their existing bounded shutdown
waits: a timeout on a waiter alone does not stop an arbitrary blocked callback.

### Combined verification before the IPC extraction

With the production sources held unchanged during verification:

| Check | Result |
| --- | --- |
| `go test ./...` | Passed, including the full runtime suite. |
| `go build -o bin/agent-host ./cmd/agent-host` | Passed; native desktop tests used the rebuilt sidecar. |
| Codex and adapter race checks | Passed after all extractions. |
| Go lint and `deadcode -test ./...` | Passed. |
| `pnpm typecheck` | Passed. |
| `pnpm test:unit` / `pnpm test:build` | Six unit tests and two build-helper tests passed. |
| `pnpm build:electron` | Passed, including Playwright client bundling. |
| Full Playwright suite | 726 passed, seven opt-in tests skipped; no retries reported. |
| ESLint / Prettier | Passed. |
| knip | Reported the pre-existing unused, untracked composer prototype. No exemption was added. |
| `git diff --check` | Passed. |

`CONTRIBUTING.md` now covers setup, run/build/test/lint commands, relevant test
boundaries, dependency-source constraints and review expectations. Dependency
versions, registries and authentication settings are unchanged; no CI was added.

### Main-window IPC ownership and input decoding

The main process now constructs `createTrustedIpc` with its IPC registrar and
an accessor for the current window contents. Caller identity is evaluated for
every invocation rather than captured at registration. Request/reply calls keep
their refusal error and log; audio keeps silent rejection for foreign frames.
Registration lifetime remains the app process, while the main window can close
and reopen. This component authorizes callers, not argument values.

The browser toolbar decoder is now a pure function in `electron/browserIpc.ts`.
It retains the existing action and field allowlists, type checks, text bound,
session errors and trusted envelope. Its request-ID allocator is called only
after validation, preserving the sequence following a rejected request.
Execution, navigation, egress and ownership policies stay in `BrowserManager`.

All 37 main-process IPC registrations match the baseline. After substituting
the injected ID allocator, the extracted browser decoder emits the same
JavaScript as the previous inline validation and request construction.

Runtime validation responsibilities traced in this checkpoint:

| Capability | Validation/ownership boundary retained |
| --- | --- |
| Main-window IPC | Object identity of both sender and main frame; same-URL iframes are refused. |
| Core connection/RPC | Connection parsing in `remote.ts`; nonempty method name, transport bounds and Go dispatcher validation for host RPCs. |
| Personal web views | Name, partition and credential-free URL checks when opening; existing keyed-view behavior retained for toolbar operations. |
| Bounds/theme | Finite coordinates and nonnegative dimensions; existing light/dark fallback preserved. |
| External links | Scheme, credentials and length checks before passing to the OS. |
| Agent browser | Session checks and user action/field decoding before execution; URL/egress policy stays in the browser implementation. |
| Voice | Main-frame authorization, model validation and `Float32Array` checks; running-state/audio-size bounds remain in `VoiceManager`. |

Eight new Node unit tests cover caller rejection, window replacement, identity
preservation, error propagation, silent audio filtering and browser request
decoding. The native macOS regression closes and recreates the app window,
checks a real sidecar ping and browser IPC, and verifies that Node globals are
not exposed to either renderer or its sandboxed visual iframe. The main window
now explicitly sets `nodeIntegration: false`, matching the installed Electron
version's existing default; sandbox and context isolation remain enabled.
The test uses isolated app data and unavailable
external-agent binaries, with no live model calls. It is skipped on platforms
where closing the last window intentionally quits the app.

Verification for the IPC checkpoint:

- All 14 Node unit tests, TypeScript checking and the Electron build passed.
- All 18 focused Playwright checks passed against the rebuilt app. After the
  explicit Node setting and iframe assertions were added, the native macOS
  test passed again against a fresh build.
- ESLint, Prettier and `git diff --check` passed. At this checkpoint, knip reported the same
  pre-existing unused composer prototype; no rule was disabled or exempted.
- The complete Go and Playwright suites last passed at the combined checkpoint
  above. They were not rerun for this IPC extraction; no Go source changed.

This is an incremental boundary extraction, not a claim that every IPC input
is now validated differently or that the complete security audit is finished.

### Background-job policy and local checks

Background-job notice decisions now live in `job_watch.go`. The job book owns
its policy, and each monitor captures a value copy before starting its
goroutine. Sampling remains every 30 seconds, progress notices every hour, and
silence notices at 10 and 30 minutes. Notice content, wake behavior, persisted
job records and process lifetime are unchanged. The monitor still owns and
stops its ticker; job completion closes its stop channel and test cleanup
joins monitors and finalizers before removing temporary storage.

The existing tests now configure only their runtime's policy. Pure decision
tests use the production defaults directly. A new test gives two runtimes
different stall thresholds and verifies their watchers remain independent.
The focused job/notice/wait tests and race-detector checks passed before
running the complete local gate.

The first complete run passed lint but exposed an intermittent Codex goal-test
timeout. The fake app-server's RPC replies and background events shared a
buffered stdout writer without synchronization. Its write/flush pairs are now
serialized; production client behavior and test expectations are unchanged.
Both Codex goal tests then passed 20 repetitions. This test-only fix has its
own local commit, separate from the runtime policy.

The abandoned, untracked composer prototype and old reduction notes were
archived byte-for-byte under ignored `tmp/abandoned-reduction/`. The prototype
had no production callers. Existing composer keyboard tests remain in the
suite. Frontend lint passed after the archive; no checks were disabled.

`make check` now runs local lint and test gates sequentially and stops on a
failure. CI is outside the user's current roadmap. No workflow, runner,
registry or authentication configuration is being added. Each verified
milestone receives a short local commit, and nothing is pushed.

The complete `make check` rerun passed: Go lint/dead-code checks, frontend
ESLint/knip/Prettier, the full Go suite, sidecar build, TypeScript checking,
14 Node unit tests, two build-helper tests, Electron build and 727 Playwright
tests. Seven opt-in tests were skipped; no retries were reported. The
production renderer build also passed. The job-monitor milestone additionally
passed focused race-detector checks. These results cover the current combined
source changes; the broader audit below remains in progress.

### Host event buffer ownership

`electron/hostEventBuffer.ts` now owns the Electron host-event queue and its
one-shot timer. Main creates one buffer for the app lifetime; delivery still
resolves the current live window. Closing and recreating a macOS window does
not replace the queue. Only adjacent text or reasoning fragments for the same
session and turn merge, retaining the first fragment's other metadata and
the newest sequence number. Non-stream events flush preceding text before
delivery, including intercepted browser requests. The 16 ms delay, wire
messages, notifications and shutdown behavior are unchanged.

Seven deterministic unit tests cover coalescing, input immutability,
session/turn separation, ordering barriers, timer cancellation, re-entrant
delivery and independent instances. They first passed against the original
buffer algorithm before the extraction. A new native E2E test sends reasoning,
text, a real local file read and final text through a loopback fake provider,
the actual Go sidecar, Electron main, preload and renderer. It checks ordered
events, complete text, sequence monotonicity and the rendered result. App data
and workspace are temporary; external agent binaries are disabled and no
external model is used.

Verification: all 21 Node unit tests, TypeScript checks, frontend lint and
the Electron build passed. All nine targeted Playwright checks passed,
including native streaming, native window recreation/isolation and renderer
streaming/background-session tests. No Go production source changed; the full
Go suite last passed at the complete local gate above.

### LSP connection construction

The private LSP connection constructor now receives its callbacks and write
timeout together, before starting the reader goroutine. Production retains
the 15-second write bound. A test can shorten one connection's timeout without
changing another server's policy. The process owner still kills a stalled
server and reaps it through `cmd.Wait`; closing the logical connection wakes
pending calls while the process owner handles its pipes. Framing, error text,
diagnostics, initialization and shutdown requests are unchanged.

The existing stalled-write test no longer mutates a package variable. New
behavioral checks cover independent connection timeouts and an immediate
server request that stalls while sending its response. The existing package
suite passed before the change; the expanded suite then passed normally and
with the race detector. LSP lint and the sidecar build passed.

The opt-in real-sidecar IDE test reached diagnostics but initially failed on
stale UI setup assumptions: it expected Agent mode after reload and assumed
workspace search had closed the explorer. A separate test-only commit makes
startup mode explicit and opens the explorer only when needed. The test then
passed through unsaved-buffer diagnostics, persisted settings, file saves,
external edits, conflict handling and terminal output. Native streaming also
passed against the rebuilt sidecar. No application mode or explorer behavior
was changed. TypeScript, ESLint and Prettier checks passed for the test edit.

At the LSP checkpoint, the full repository gate had not been rerun for the
bounded host-buffer and LSP changes. The focused checks above covered their
modified boundaries; the combined MCP checkpoint below supersedes that limit.

### MCP client responsibilities

The MCP client's protocol data, request routing and diagnostics now have
separate files in the same package. `client.go` retains connection setup,
handshake, lifecycle accessors and tool operations. `client_rpc.go` groups
pending request lifetimes, cancellation, dispatch and server-request replies;
`protocol.go` holds public protocol values and data; `diagnostics.go` owns
bounded server log tails. No new interface or dependency was introduced.
All five extracted declaration blocks were compared with the preceding
commit and are byte-for-byte unchanged. Public API names and types, JSON tags,
timeouts, transport workers, process cleanup and error behavior are preserved.

Three new loopback HTTP tests first passed against the original implementation.
They cover releasing an accepted pending request on close, cancellation and a
late reply followed by another successful request, and cancellation during
the HTTP send itself. That last distinction is intentional existing behavior:
only a request already waiting for its RPC reply sends the separate MCP
cancellation notification. The test observes the real transport's send boundary
instead of relying on a sleep. It also checks that an intervening batched SSE
tool-list notification is delivered.

The expanded MCP suite passed normally and with the race detector, including
real dummy-server stdio and HTTP/SSE tests. Focused runtime and agent-host
integration tests passed, covering tool execution, trust, cancellation,
configuration, status events and external-agent MCP prompts. These focused
checks establish the changed module boundaries.

The complete `make check` then passed for the combined host-buffer, LSP and
MCP milestones: Go lint/dead-code checks, frontend ESLint/knip/Prettier,
the full Go suite, sidecar build, TypeScript checking, 21 Node unit tests,
two build-helper tests, Electron build and 728 Playwright tests. Seven
opt-in tests were skipped; no retries were reported. MCP race checks passed
separately. No live model or external provider was used for the new tests.

### Provider stream ownership

One private `providerStream` now owns each model round's chunk channel,
buffered completion result and derived cancellation function. Both plain and
tool-enabled rounds use its constructor. The provider worker was moved
unchanged; capacities, outer-slice snapshots, metadata, panic handling and
generation timing are preserved. The collectors retain their existing
cancellation and waiting order, including early plain-round returns.

Two characterization tests ran against the original implementation for both
plain and tool-enabled turns. They verify round-context cancellation without
cancelling the turn, session/call metadata, independent inputs and absent
tool definitions on the plain path. The full agent suite passed normally
and with the race detector after extraction. Agent lint and the sidecar build
passed. Focused runtime/dispatcher shutdown checks and the native streaming
E2E test also passed against the rebuilt sidecar.

[Resource lifetimes](RESOURCE-LIFETIMES.md) records the inspected ownership
contracts and outstanding review paths. An AST inventory includes 61 Go
launch sites at this checkpoint. Source inventory and green tests alone
do not establish termination of every worker. The complete repository gate
last passed at the MCP checkpoint above; it was not repeated for this
bounded agent-loop change.

### Codex discovery policy and behavioral coverage

Discovery pacing belongs to each runtime's `codexDiscovery`, initialized to
the unscaled production delay by `WithKeyStore`. The Codex fixture accelerates
only its own runtime. Production still waits one second before the first scan,
one minute between scans, 25 ms per listed thread, 100 ms before history sync,
and one second while foreground turns are busy. Timer cancellation, CLI
requests, persistence, deletion tombstones and shutdown ordering are unchanged.

The package-global sync observer was removed. Its test now counts real history
probe requests in the fake app-server's log, verifying that an unchanged thread
causes no extra probe and an updated one does. This stronger test passed before
the production hook was removed. A new runtime-isolation test verifies that
accelerating one runtime leaves another runtime's waits intact and cancellable.

The complete Go suite passed, including the shared constructor and Codex
fixture's callers. Discovery, Claude discovery/import and stale-cache tests
passed with the race detector. Repository-wide lint/dead-code checks and the
sidecar build passed. All 25 selected Playwright checks passed without retries:
24 Codex UI checks use the stub bridge; the native IPC check uses the real
sidecar and closes/recreates the macOS window. No live Codex account or model
call was used. The entire Playwright suite last passed at the MCP checkpoint.

The resource map now records Codex and Claude discovery and linked-session
open sync. It preserves the distinction between joined discovery workers and
open-sync workers whose complete shutdown behavior remains under review.

### Shared desktop IPC channel signatures

`contracts/desktopIpc.d.ts` now gives main registrations and preload transport
calls one channel contract, deriving request arguments and replies from the
existing public bridge. It distinguishes the 36 request/reply channels,
fire-and-forget audio and five pushed event subscriptions. Main's outgoing
`webContents.send` calls remain outside this static facade. The renderer still
receives only the named `PaladinBridge` capabilities; no raw transport is exposed.

The contract has no runtime imports or new dependencies. Preload uses the
existing Electron object through a narrower static type. After inlining that
identity alias, emitted JavaScript matches the preceding commit; the trusted
main registrar's emitted JavaScript matches directly. Existing caller checks,
argument guards, error text, defaults, subscriptions and cleanup are unchanged.
The declarations describe valid messages; incoming values still require the
existing runtime checks.

A compiler fixture first failed against the untyped registrations, then passed
with the shared contract. It checks valid operations and 15 rejected examples
covering unknown channels, wrong arguments or replies, typed voice events and
message direction. It runs with the installed TypeScript compiler as part of
`pnpm test:unit`. All 22 Node tests, TypeScript checks, frontend lint and the
Electron build passed. The fixture normalizes its virtual source path for
Windows compiler hosts; its test and lint checks passed again after that change.
Windows execution was not available in this macOS run.

The complete `make check` passed for this and the preceding provider/discovery
milestones: Go lint/dead-code checks, frontend ESLint/knip/Prettier, the full Go
suite, sidecar build, TypeScript checking, all 22 Node unit tests, two build-helper
tests, Electron build and 728 Playwright tests. Seven opt-in tests were skipped;
no retries were reported. The isolated native browser smoke passed separately
across tabs, popups, frames, forms, transfers, dialogs, viewport, handoff and
network policy. The broader ownership and runtime-validation audit remains open.

### Open-session refresh ownership

Each runtime's `openSessionSyncs` now owns the pending background refreshes
scheduled by opening a conversation. Its zero value is usable, and its map
contains only session IDs and completion channels. Session lifecycle code no
longer manipulates a typeless map or asserts its stored channel type. Work and
waiting happen outside the tracking lock. A worker releases its entry before
notifying waiters, allowing a subsequent open to schedule another refresh.

The existing policies are retained: opening does not wait for external history,
duplicate opens share pending work, changed history publishes `session/refresh`,
and deletion waits at most 20 seconds. A timed-out wait does not cancel or
forget work. Its timer is now explicitly stopped when the wait returns.
Reader contexts, log messages, persistence and runtime shutdown are unchanged.
Shutdown cancels Codex reads through `sideCtx`; it does not join open-triggered
workers, and Claude file reads must return themselves. Session-lock waits and
post-shutdown completion still need dedicated integration coverage.

The existing open/delete regressions using a fake external process passed before
the refactor. Four new owner tests cover concurrent coalescing, independent sessions
and runtimes, completion, subsequent refreshes, and the full timeout without
forgetting work. They use the standard library's `testing/synctest` clock,
with no real sleeps or new dependency. They failed before the owner existed and
passed after implementation. The focused race-enabled checks also passed for
the owner, Codex history reconciliation/open/delete, and Claude discovery/import.

The complete Go suite, repository lint and the sidecar build passed. Four
selected Playwright checks passed: native streaming and window recreation used
the rebuilt sidecar, while two session-switching checks used the stub renderer
bridge. The complete desktop suite last passed at the IPC checkpoint above;
it was not repeated for this Go-only change.

### Claude discovery lifecycle coverage

New characterization tests exercise the actual discovery worker, rather than
calling only its scan method. An isolated Claude transcript is imported through
background startup, produces the refresh event and retains its saved history.
Repeated startup is safe, shutdown joins the worker, and a late window cannot
leave another worker running. A separate test races 32 startup callers with
runtime shutdown and checks that all callers and the worker finish.

All three Claude discovery tests, including the existing import/tombstone test,
passed normally and for 20 race-detector repetitions. Repository lint passed.
This milestone changes tests and documentation only; the complete Go suite and
four selected desktop E2E checks passed for the preceding production sources.
No live CLI account or model call was used. The worker still relies on local
filesystem operations returning before it can observe cancellation and exit.

### Terminal input ownership

Each terminal process now constructs a private `terminalInput` with its writer.
This component owns pending input, byte accounting and the on-demand drainer;
the process object retains PTY setup, output, resize and process lifetime.
The send/drain algorithms match the preceding commit after mechanical type and
field renaming. The writer interface preserves `io.WriteString` dispatch to the
same PTY file and also allows deterministic input tests without launching shells.

Limits and behavior are unchanged: one drainer, 1 MiB of pending input excluding
the current write, the existing overflow error, ordered delivery, and dropping
the queue on a write failure. Later sends may try again. The process reader
still owns closing the PTY; close/close-all signal processes without joining
workers. A blocked output sink can delay the reader's close and reap path.

The existing real PTY, pipe and JSONL protocol tests passed before extraction.
Four new deterministic tests cover ordering and idle restart, the exact byte
budget and overflow, error cleanup/retry and independent terminal queues.
They failed before the input owner existed and passed after implementation.
The expanded terminal checks passed with the race detector. Repository lint
and the sidecar build passed. All 14 selected Playwright checks passed: real
sidecar IDE/terminal, native host streaming and 12 stub-renderer terminal flows.
The complete Go suite also passed, including the preceding Claude discovery
test milestone. The complete desktop suite last passed at the IPC checkpoint
above; it was not repeated for this Go-only extraction.

### Terminal process lifecycle coverage

Three Unix characterization tests now cover terminal close and close-all using
isolated noninteractive fixture shells. They check that exit events follow
shell reaping and entry removal, that a child in the shell's process group is
terminated, and that close-all returns while output delivery is blocked.
Releasing that callback then allows the reader and reap path to finish.
The child ignores terminal hangup, so merely closing the PTY is insufficient.
These checks ran on macOS; they were not run on Windows or other Unix systems.

An ignored compiler-overlay control omitted process-group termination while
retaining shell termination. The child test failed as intended because the
child remained alive. Independent fixture cleanup removed it, and a process
probe confirmed it was gone. The production source was never changed for the
control. All three tests passed normally and for ten race-detector repetitions
against the unchanged production code. Repository lint passed.

This milestone changes tests and documentation only. The full Go suite and
14 selected desktop checks passed at the preceding terminal input checkpoint.
Interactive job-control groups and startup/close races remain separate review
paths; the tests do not change or broaden the existing cleanup policy.

### Agent browser request ownership and message types

`BrowserRequestQueue` now owns per-session ordering, promise-tail cleanup and
reply formatting. The manager updates page activity before enqueueing, then
delegates through a constructor-injected dispatch callback. It retains native
pages, navigation, ownership/authorization and UI state. There is no new
cancellation, timeout or queue-capacity policy: underlying actions still own
completion, and closing pages or stopping the manager does not cancel requests.

The browser's six message/value declarations now live in
`contracts/browser.d.ts`, with no Electron or Playwright imports. Existing
`browser.ts` message/value type exports forward to these declarations. The
desktop bridge reuses the bounds and element types instead of repeating their
shapes. Runtime guards remain at the privileged boundary; declarations do not
validate incoming values.

Six behavioral tests first passed against the original manager's execute path,
then against the isolated request owner. They cover deferred dispatch, request
identity and complete replies, ordering while an earlier tail finishes,
cross-session concurrency, failure recovery, synchronous throws and independent
owners. They use controllable promises and an event-loop turn, with no browser
or real-time sleep. The final fixture refuses runtime imports, keeping the
request owner independent of privileged implementations.

AST comparisons confirmed all six moved declaration shapes and the queue
algorithm match the preceding implementation. Emitted JavaScript for browser
actions and the toolbar decoder is unchanged. TypeScript checks, all 28 Node
unit tests, frontend lint, Electron build and production renderer build passed.
The isolated native browser smoke passed across the full action set. The new
compiled module is included by the existing `dist-electron/**` packaging glob;
packaging configuration and dependencies are unchanged.

The complete `make check` then passed for the combined terminal and browser
milestones: Go lint/dead-code checks, frontend ESLint/knip/Prettier, the full Go
suite, sidecar build, TypeScript checking, all 28 Node unit tests, two build-helper
tests, Electron build and 728 Playwright tests. Seven opt-in tests were skipped;
no retries were reported. The broader audit remains in progress.

### Claude client lifecycle characterization

Three fake-process tests now establish transport behavior before separating the
client's responsibilities. A blocked host callback does not block ordinary
replies; explicit CLI cancellation ends it without a stale response. Closing
the client cancels callbacks, releases a pending call, removes its registration
and reports `Done` after process reaping. A CLI that exits immediately after a
large final result leaves that result intact in the subscription queue.

The fake CLI adds opt-in test control messages and an exit-after-result scenario;
existing runtime flows are unchanged. The complete Claude package passed normally
and with the race detector, and the runtime's Claude tests passed with the updated
fixture. Repository lint passed. Production sources are unchanged at this
checkpoint; the complete repository gate last passed at the browser checkpoint.

The resource map distinguishes process reaping from callback completion. Close
cancels callback contexts but does not join arbitrary callback code. It also
preserves the current stdout-drain order and shutdown escalation. Ownership of
runtime watchers, adopted turns and warm-up work remains a separate review.

### Claude client responsibilities

The Claude client now separates CLI lookup (`binary.go`), protocol values and
options (`protocol.go`), queued events (`subscription.go`), outbound calls
(`client_rpc.go`) and reader routing/process reaping (`client_read.go`).
`client.go` retains construction, lifecycle accessors, close and model catalog
projection. These files remain in the same package, so callers use the same API.

The six moved declaration blocks and the remaining source match the preceding
implementation byte for byte apart from imports and the relocated constants.
Command arguments, request envelopes, error text, queue semantics, cancellation
and shutdown ordering are unchanged. The launch-site inventory still contains
61 sites; the incoming control worker is now located with reader routing.

The Claude package passed normally and with the race detector. The full Go
suite, repository lint, the sidecar and Electron builds, and eight focused
Playwright checks passed.
Six checks use the stub bridge for Claude UI behavior; two run the real desktop
and sidecar for streaming and IPC isolation/window recreation. No live provider
or Claude account is used by these checks.

### Claude thread handoff characterization

Three runtime integration tests exercise the live thread through the fake CLI.
Idle assistant output becomes a persisted resume turn and leaves the next user
turn usable. An idle question waits for a resume turn, accepts its answer and
persists the reply. Protocol-side prompt counts establish that neither path
manufactures a new user prompt.

With another session holding the sole scheduling slot, an idle question queues
its adoption. Cancelling that queued turn retires the waiting CLI; a later
user message succeeds. The fixture emits these events only for explicit test
control messages. Its existing question payload and ordinary prompt behavior
are preserved. Production code is unchanged at this checkpoint.

The new tests passed against the existing implementation, including five
race-detector repetitions. The affected Claude protocol and runtime tests
passed with the updated fixture. Repository lint and documentation formatting
passed; the full Go suite and desktop E2E checks last passed at the preceding
Claude client extraction checkpoint.

### Claude thread reader ownership

`claude_thread_turns.go` groups acquisition, control routing, release, idle
watching and autonomous-turn adoption. Connection startup now claims an existing
thread through `acquire`, alongside its matching release operation. The shared
mutex still protects callback registration before release cancels and joins
that run. No additional interface, worker or cancellation policy is introduced.

The four relocated methods are byte-identical to the preceding implementation.
The acquisition operations, lock/unlock order and refusal text are unchanged;
the rest of the connection source also matches after removing the relocated
methods and their imports. The launch-site inventory remains at 61.

The full Go suite, repository lint and sidecar build passed. Normal turns,
stop/steer, questions and the new idle handoffs passed five race-detector
repetitions. Eight focused desktop E2E checks passed against the rebuilt
sidecar: six stub-backed Claude UI checks and two native streaming/IPC checks.
Live Claude/provider tests remain disabled. The wider startup, removal and
shutdown review remains open in the resource map.

### Codex manager test lifetime

The slow-start responsiveness test now observes the fake app-server's startup
counter before calling `Live` and Close. It verifies that initialization is
still pending and that `Live` returns no client. Cleanup cancels the startup
request and joins both test callers before their temporary fixture is removed,
including when the responsiveness assertion fails. It no longer relies on a
200 ms sleep or leaves its startup caller running after test return.

The test passed 20 race-detector repetitions. The complete Codex package passed
normally and with races enabled, and package lint passed. A temporary compiler
overlay that deliberately made Close wait for startup failed at the intended
responsiveness assertion and completed cleanup. The overlay is ignored output;
production sources and manager policy are unchanged. The full Go suite and
focused desktop E2E checks last passed at the thread handoff checkpoint.

The resource map now records the inspected Codex transport, write and manager
ownership alongside Claude. A call's context still does not interrupt its
serialized write, and manager Close still does not cancel a concurrent start.
Successful-start/shutdown overlap and runtime watcher edges remain open.

### Browser IPC behavior characterization

Eight Node tests now exercise the ten browser toolbar IPC registrations before
their extraction from main. The fixture evaluates the actual handler nodes
with fake browser/host services, without launching Electron or using a network.
It covers all channels, invalid-input side effects, error precedence, delegated
values/results, finite bounds, error identity/fallbacks and request-ID ownership.

A deferred tool-policy lookup verifies that actions can proceed while an open
waits, IDs follow execution order, and the current connection is checked after
the lookup finishes. Failed lookups retain the existing network policy. Inputs
intentionally validated downstream, including URL strings, retain that boundary.

All 36 Node unit tests, TypeScript checking and frontend lint passed. This
checkpoint changes tests and their local gate only; production code is unchanged.
The full Go suite and focused desktop E2E checks last passed at the Claude
thread handoff checkpoint. The source-node fixture will be replaced by direct
module registration when the browser handlers move.

### Browser IPC registration ownership

`browserUiIpc.ts` now registers the ten toolbar channels with the existing
trusted registrar, a narrow view of the browser service, a tool-behavior lookup
and a current-connection callback. The registration owns the app-lifetime ID
sequence. The shared finite bounds guard moved into `browserIpc.ts`; main
reuses the existing contract's bounds shape. No runtime dependency on Electron
or the browser implementation is added to the registration module.

The eight characterization tests now call that module directly; their
temporary source-node extraction fixture is gone. Emitted-JavaScript
comparisons establish that all ten handler algorithms and the shared bounds
guard match the preceding implementation after substituting the injected
callbacks. Main still supplies the same three-second host lookup and reads
the current connection. All 37 channel names and their registration order
match the baseline.

The [desktop IPC inventory](IPC-BOUNDARIES.md) maps the 36 request/reply
channels and audio send to their actual guards and service owners. Its names
match the shared contract exactly. It distinguishes main-frame authorization
from argument validation and records existing keyed-view/fallback behavior.
The native window-recreation check also exercises both surfaces' different
invalid-bounds responses and malformed browser-open arguments.

All 36 Node unit tests, TypeScript checking, frontend lint and the Electron
build passed. The isolated native browser smoke passed across its full action
set. The complete Playwright run passed 728 tests with seven skipped, including
the native streaming and expanded window-recreation checks. Live provider
tests were not enabled. The existing packaging glob includes the new compiled
module; dependencies and packaging configuration are unchanged. No Go source
changed, so the Go suite was not repeated for this desktop-only extraction.

### Shell process-tracker dependency

Each shell tool now receives its concrete process tracker at construction.
`NewShellTool` keeps the process-wide `procstat.Default` used by the resources
RPC; the private constructor permits isolated trackers. Job startup uses that
instance dependency instead of a replaceable package variable. Public
constructor signatures, session attribution, process cleanup, output, job
records and notification policy are unchanged.

The isolation test first failed while job startup still used the package
variable, then passed after using the instance tracker. Two tools with the
same session ID now demonstrate independent injected trackers, including
finishing one job while the other remains tracked. A separate test verifies
shared production accounting and removal after cancellation. Existing
foreground/background tests use explicit file gates instead of hoping a
short sleep leaves time to observe the process. Cleanup observes finalization
before deleting fixtures, and the foreground caller is joined.

Focused tracking, ownership and cancellation tests passed, including ten
race-detector repetitions; repository lint passed. The resource map now traces
spawn, tracking, logical cancellation, process wait, observer finalization and
runtime notices together. It distinguishes logical completion from process
finalization and retains the outstanding shutdown/race questions.

The full Go suite, sidecar build and seven focused desktop checks passed.
The Go suite includes the real-stdio shell job/start/kill path. Six desktop
checks use the stub bridge for resource display; one uses the real Electron
app and sidecar with a local streaming fixture. The broader process/shutdown
audit remains open; no release or dependency settings changed.

### Shell resource accounting over stdio

The existing real-stdio running-job test now checks the session's resource
snapshot before cancellation and its disappearance afterward. It still checks
the running-jobs list, cancellation result and unknown-job refusal. A failed
assertion also requests fixture-job cleanup. Unsupported samplers keep their
existing job-control checks; the current macOS runs exercised resource figures.

Three runs passed against a newly built sidecar and a local fake model. An
ignored compiler overlay that gave the default shell a private tracker failed
at the resource-presence assertion, establishing that the test crosses the
actual default-constructor/RPC boundary. Package lint passed. Existing runtime
job/monitor/wakeup tests also passed with the race detector. These checks add
coverage; production sources are unchanged from the tracker checkpoint.

### Job handoff and finalization ordering

A new concurrent observer test reproduced a race between foreground handoff
and completion: JSON serialization read the record while completion mutated
it, and a monitor could register after the finalizer had already stopped it.
The test checks that any persisted record is finalized and that monitors exit
after the callbacks finish, without waiting for their next periodic tick.

`jobBook` now reuses `keyedLock` to serialize each job's start, spawn, handoff
and record finalization, including their disk writes and monitor transitions.
The per-job gate is acquired before the short map lock. Disk I/O does not hold
the shared live-map lock or another job's gate. `finalizeRecord` returns a
snapshot; `JobFinished` publishes refresh, closes waiters and requests wakeup
after releasing the gate. Its finalizer wait-group scope still covers those
effects. Keyed entries disappear when no caller holds or waits for them.

The regression first failed with race reports and a live monitor; twenty
race-detector repetitions passed after the fix. Persisted fields, callback
signatures, notification conditions, timer values and public errors are
unchanged. The launch-site inventory remains at 61; no worker was added.

The full Go suite, repository lint and sidecar build passed after the fix.
The broader runtime job/monitor/revert/wakeup checks passed five race-detector
repetitions. Seven focused desktop resource/streaming checks passed against
the rebuilt sidecar. The stdio job/resource E2E also passed within the full Go
suite. Cross-platform host termination, orphan-record writes and observer
blocking remain separate lifecycle review items.

### Recovered job ownership across sessions

A persisted unfinished job was hidden whenever the current sidecar had a
live job with the same short ID, even in another session. This could omit a
running process from undo's blocking-job preview and let a revert proceed.
Recovery now compares the record's session directory with the live job's
directory before treating them as the same job. Directory ownership also
works when legacy metadata has no session ID; equivalent directory spellings
still match. Persisted fields, process probing, stopping policy and errors
remain unchanged.

The directory-ownership regression and the runtime undo regression both
failed before the fix. Tests also cover current jobs, legacy owner metadata,
equivalent directory paths and finalized records. The undo regression only
probes a process group; it never requests its termination.

The full Go suite, repository lint and sidecar build passed. The focused
recovery/undo checks passed ten race-detector repetitions. Thirteen desktop
checks passed: twelve renderer undo/worktree tests and one native Electron
streaming test against the rebuilt sidecar. Stdio undo/recovery also passed
within the full Go suite. The broader goal remains in progress.

### Guest prompt boundary characterization

Eight new Node checks exercise the agent browser's actual preload and its
inline synchronous prompt listener before extraction. They cover the single
guest capability (including subframes), coercion and UTF-16 text bounds,
channel refusal before activity lookup, malformed inputs, delayed replies,
current per-page receivers and unchanged receiver errors. Integration with
`BrowserPageActivity` checks duplicate prompt dismissal, answering, close and
prearmed decisions. Production sources are unchanged at this checkpoint.

All 44 Node unit checks, frontend lint, the Electron build and the isolated
native browser smoke passed. The smoke uses a temporary profile and local
fixture server; live browser/model checks were disabled.

### Guest prompt registration ownership

`browserPrompt.ts` now owns the guest's synchronous prompt validation and
reply rendezvous. Browser page creation supplies its own contents and a getter
for the current activity receiver. The module has no Electron runtime import;
its source port accepts only the event it registers and its activity port
exposes only `receiveDialog`. `browserPreload.ts` uses a separate type-only
guest channel/reply contract instead of asserting its IPC result type.

The eight characterization tests now call that module directly; the temporary
AST extraction is removed. The native browser fixture additionally exercises
prompt dismissal, guest iframe capability isolation and pending-prompt teardown
followed by reopening the same session. Validation order, text limits,
coercion, reply timing, dialog behavior and error propagation are preserved.

An attempted native `srcdoc` iframe prompt check failed with Electron's
`prompt() is not supported` error. Repeating it with the committed browser and
preload reproduced the same result. This is an existing limitation, not a
verified subframe capability; the extraction does not change it. The Node
preload check establishes behavior when the preload runs in a subframe, not
whether Electron injects it into every iframe.

All 44 Node unit checks, both build-script checks, renderer/E2E type checks,
frontend lint and the Electron build passed. The full desktop suite passed
728 tests with seven skipped. The extended isolated native browser smoke
passed, including prompt dismissal, iframe capability isolation and closing
and reopening a page with a pending prompt. An emitted-JavaScript comparison
matched the original listener after substituting the activity getter.
The new main module is included by the existing `dist-electron/**` package
glob; the sandboxed preload retains only its Electron runtime dependency.

### Typed main-to-renderer event delivery

All nine desktop push sites now use `sendDesktopEvent` and the same five-channel
map as preload subscriptions. The adapter takes an explicit destination and
adds no cache, buffering, retry or error handling. Existing caller guards,
reload catches, notification side effects and uncaught error paths remain in
place. Personal-view snapshots have a concrete wire shape; heterogeneous host
payloads stay `unknown`, and the renderer's public bridge types are unchanged.

The extended native IPC test first passed against the previous implementation.
It drives the real maximize/unmaximize notification listener, proves that one
subscription detaches while another still receives the same event, and repeats
after window recreation. Four new Node checks cover argument/payload identity,
method receiver binding, missing destinations, synchronous errors and all five
channels through the actual preload. The compiler fixture first failed without
the outgoing contract, then passed with negative checks for channel direction,
payload types and argument counts. A compiled comparison of all nine send
sites matches after transport substitution, preserving surrounding control flow.

A lint guard rejects direct `webContents.send` access in main, including the
optional chaining and quoted properties. Its regression first failed with
the guard absent, then passed with the effective configuration. The guard
enforces the main module's convention; it does not track arbitrary aliases or
replace IPC runtime validation.

All 49 Node unit checks, both packaging-helper checks, TypeScript checks,
frontend lint and the Electron build passed. The full desktop suite passed
728 tests with seven skipped, including native IPC/window recreation and real
sidecar streaming. The isolated native browser smoke also passed through the
updated browser-state forwarding path. The existing package glob includes the
new main module; no dependency or public bridge capability was added.

### Sidecar envelope characterization

Four new fake-process tests characterize JSONL decoding through public
`Sidecar.invoke` and event callbacks before extraction. They establish string
event precedence over reply fields, unknown event payload retention, boolean
success checks, falsey/missing results, exact string/object/fallback error
messages, bounded diagnostics and recoverable IDs in broken JSON. Unknown
replies and values leave the active call alone, and the bridge remains usable
after rejected packets. All 22 sidecar integration checks passed against the
unchanged implementation, alongside TypeScript and frontend lint.

### Sidecar protocol ownership

`sidecarProtocol.ts` now classifies envelopes into explicit outcomes without
owning requests, processes, clocks or log callbacks. `Sidecar.handleLine`
dispatches those outcomes; pending-method errors, broken-JSON ID recovery,
logging, settlement and timer cleanup remain with the transport owner. Reply
error text uses `null` for success, so an empty error message still rejects.
The existing JSONL admission rules, event precedence and legacy ID coercion
are retained, rather than introducing stricter validation during extraction.

The existing host types now live in `contracts/host.d.ts`, keeping transport
independent of notification formatting. The previous `sidecar.ts` and
`turnNotify.ts` type exports remain available. Six direct decoder tests cover
the declared outcomes and compatibility cases without Node/Electron runtime
dependencies. The previously committed fake-process characterization remains
the integration check for dispatch effects and exact errors.

A controlled comparison of 1129 packet/callback cases matched the old and new
delivery, diagnostics, settlement, timer cleanup and thrown errors. The
non-decoding sidecar code and notification formatter emit identical JavaScript
after excluding the extracted method/helper. The comparison also retains the
legacy exception for an ID object that cannot be converted to a string; this
extraction does not add a new policy for unsupported ID shapes.

All 55 Node unit checks, both packaging-helper checks, TypeScript checks,
frontend lint and the Electron build passed. The full desktop suite passed
732 tests with seven skipped, including all 22 sidecar cases, native window
recreation and real-sidecar streaming. The isolated native browser smoke also
passed. The existing package glob includes the new decoder module; the shared
host declarations add no runtime import or dependency.

### Background Codex refresh cancellation

The runtime's refresh lifetime test now opens a linked session against a
separate fake-CLI process that withholds a history reply. It waits for the
request to arrive before cancelling the runtime context, so startup failure or client
retirement cannot masquerade as successful read cancellation. The captured
refresh completion signal must close while the shared client remains live.
A second case uses `ShutdownTurns` and also checks client retirement. Neither
case changes local history, writes a sync checkpoint, publishes a refresh or
starts a model turn. Cleanup joins the worker before removing its workspace.

A temporary compiler overlay replaced the reader's runtime-derived context
with `context.Background`; the cancellation case then failed at its completion
watchdog and cleanup still released the worker. The original implementation
passes. Production sources, shutdown order and wait policies are unchanged.
These checks cover in-flight Codex RPC reads, not workers blocked on session
locks or Claude filesystem reads, and do not claim that shutdown joins every
background refresh.

The full Go suite and repository lint passed. Refresh/coalescing/deletion checks
passed ten race-detector repetitions. A fresh real-stdio shutdown/persistence
E2E passed in addition to the full suite. The test-only fake mode withholds
replies without adding another worker; production sources are unchanged.

### Codex replay event delivery

History projection previously created a buffered UI-event channel and one
goroutine to discard its chunks, then closed and joined that worker for every
stored turn. The private `codexRun` now receives an explicit event-delivery
function. Live turns supply their existing blocking channel send; replay
supplies a discard function. The same item handlers still produce saved rows,
and `send` still stamps the owning session before delivery. Public signatures,
event data, persistence and cancellation policies are unchanged.

Two deterministic tests first passed against the channel implementation. One
projects 400 command results and checks the saved user message, result order,
exact output and error status. The other verifies session stamping and live
backpressure through an unbuffered channel. Their `synctest` bubbles detect
blocked work without sleeps or leaked watchdog helpers. Both pass with the
explicit delivery function, alongside the existing completed-command check.

The strengthened replay/output tests also passed against the committed
channel implementation through a compiler overlay. Replay, live backpressure,
compaction and retained-metadata checks passed twenty race-detector
repetitions. The full Go suite, repository lint, sidecar build and native
desktop streaming E2E passed after the change. This removes one production
goroutine launch site and introduces no replacement worker.

### Codex command repair lifetime

Background command-card repair used an independent context for its history
read, allowing it to keep waiting after runtime cancellation. A regression
test first demonstrated the blocked read against a fake CLI. Repair now
derives that context from the runtime's metadata lifetime, retaining the
existing 45-second timeout. The test checks worker completion while the shared
client stays live, unchanged saved history, no refresh and no model turn.
Normal command repair remains covered by the existing integration test.

The once-per-session scheduling and repair operations now live together in
`runtime/codex_repair.go`, separate from live card translation and steering.
The move retains private signatures, candidate selection, transcript locking,
patching and notification behavior. Cancellation returns through the existing
read-error path; shutdown gains no new wait or client-retirement policy.

The full Go suite, repository lint and sidecar build passed. Cancellation and
normal repair passed ten race-detector repetitions, and a fresh native Electron
streaming E2E passed against the rebuilt sidecar and a loopback model fixture.
A source comparison confirms the extraction changes only the context parent
and its explanatory comment.

### Language-server cleanup ownership

Broken and idle language servers previously left the manager's active map
before their stop operations finished. Close waited only for the servers still
in that map, so it could return before removed servers exited. Deterministic
regressions first reproduced both paths with a closed transport and a held
exit signal. Each case now checks three concurrent Close callers as well.

The manager tracks stop completion across all removal paths. Registration and
the existing closed admission gate share its mutex, preventing new uncounted
stops after Close starts waiting. Broken cleanup remains asynchronous, idle
cleanup remains serial, and Close stops its active servers concurrently. The
server's shutdown protocol, deadlines, process-group handling, diagnostics and
public API are unchanged. Connection/reaper worker joins remain separate audit
items; this change guarantees completion of the registered stop operations.

The full Go suite, repository lint and sidecar build passed. Shutdown, idle
termination and warm-up/close checks passed ten race-detector repetitions.
A fresh IDE E2E passed through the rebuilt sidecar and a local fake language
server, covering unsaved-buffer diagnostics, file editing and terminal use.

### MCP configuration cleanup ownership

Configuration reconciliation previously removed or replaced an MCP server's
active entry before asynchronous transport cleanup finished. Close could miss
that cleanup entirely. Deterministic tests first reproduced both cases with
a held transport close and three concurrent Close callers. The manager now
registers removals under the same mutex as its closed admission gate, before
releasing old entries. Every Close caller waits for registered removals.

Configuration cleanup stays asynchronous. Server generations, notifications,
filters, trust, error handling, persisted configuration and wire APIs retain
their existing behavior. Pending connection/relist/watch workers, restart
cleanup and external status callbacks are separate lifetime audit items; the
new wait group deliberately accounts only for removal operations.

A real-stdio E2E starts the local MCP dummy, changes its configuration from
eight exposed tools to one, observes that replacement's ready event, removes
the server, checks its saved config and verifies successful host exit after
EOF. It uses isolated data and no inference or installed external agents.

The full Go suite, the complete MCP suite with the race detector and repository
lint passed. All eleven MCP settings/removal Playwright checks passed with the
fake bridge. The real-stdio E2E also passed a fresh run with an explicit
successful-exit assertion, verifying the process result as well as completion.

### MCP connection startup ownership

An MCP connection attempt can own a transport before installing it on its
server entry. Shutdown previously cancelled that attempt but could return
while its transport cleanup was still running. A real HTTP regression first
reproduced this by accepting the initial tool listing without a reply, then
holding session deletion after cancellation. All three Close callers returned
prematurely. A second regression showed that a caller already holding the
server lock could still begin a connection after shutdown sealed admission.

Connection registration now shares the manager's close gate. Close joins
registered connection resource work after stopping current server entries.
The existing setup and generation checks live in `connectClient`, which ends
its resource accounting before the outer worker publishes status. A gated
ready-callback test preserves the ability to call Close and wait for it from
status delivery; counting that callback would create a self-join deadlock.

The outer worker retains startup-context cancellation and readiness closure
after status delivery. Protocol messages, startup deadlines, generation
handling and transport cleanup policies are unchanged. This boundary joins
resource work, not external callback completion, relist/watch workers or
restart cleanup; those remain explicit audit items.

The cleanup test also covers an entry removed from configuration before Close,
so setup work cannot escape the wait by leaving the active map. The expanded
startup, admission and callback checks passed ten race-detector repetitions.
The full Go suite, complete MCP race suite, repository lint and a fresh
real-stdio MCP reconfiguration/removal/shutdown E2E passed.

A temporary compiler overlay moved resource completion after callback delivery;
the callback test then failed at its two-second watchdog and cleaned up normally.
Production source was unchanged by that probe. A source comparison confirms
the extracted connection logic retains the preceding implementation apart
from status publication, now performed by the outer worker.

### MCP restart cleanup ownership

Restart detached the old client before closing its transport. Shutdown could
therefore see an empty client slot and return while restart cleanup continued.
A deterministic regression first reproduced three concurrent Close callers
returning before a held transport close was released.

Restart now registers cleanup under the manager mutex during its runnable
server lookup. The closing-work group covers both reset and removal operations;
reset finishes its accounting before ensure starts or publishes the next
connection. Generation changes, failure-state reset, error strings, validation,
transport deadlines and synchronous restart cleanup are unchanged.

A controlled HTTP test keeps the new listing pending while restart's starting
callback calls Close and waits. This compatibility test passes against the
preceding commit. A temporary compiler overlay counted the whole restart call,
including notification delivery; the test then failed at its watchdog and
cleaned up normally. The probe did not modify production source.

The real-stdio MCP E2E now exercises restart as well as reconfiguration,
removal, saved config and successful host exit. It polls current server state
after restart rather than accepting an earlier retained ready event.

The full Go suite, complete MCP race suite, repository lint and expanded
real-stdio E2E passed. The focused restart/removal and callback checks also
passed. No dependency, protocol or persisted-format changes were introduced.

### MCP tool-refresh ownership

Tool-list notifications previously launched a client callback worker which
then launched another worker to refresh the manager's list. The manager now
uses the client's existing asynchronous callback worker directly. A real HTTP
characterization first confirmed that a blocked tools-changed callback does
not hold up the RPC reply in the same response batch. The client option now
documents that existing asynchronous behavior.

Shutdown also missed refresh work that had not returned after transport
closure. A deterministic held-send regression first reproduced three Close
callers returning before the refresh finished. Connection setup and refresh
resource work now share the manager's admission gate and server-work group.
The extracted refresh operation completes its accounting before status
delivery, preserving callback-close compatibility. Context cancellation stays
after status delivery; generation checks, result installation and error policy
retain the preceding implementation.

A source comparison confirms the extracted list-processing logic is unchanged
apart from status publication. A temporary compiler overlay counted status
delivery as refresh work; the callback test failed at its watchdog and cleaned
up normally. Production source was unchanged by that probe. This removes one
production goroutine launch site without adding another.

The real-stdio E2E now invokes the local dummy's grow tool through a loopback
model fixture and observes the nine-tool status after tools/list_changed,
before continuing through configuration, restart, removal and successful host
shutdown. No live model or installed external agent is used.

The full Go suite, complete MCP race suite, repository lint and expanded
real-stdio E2E passed. Focused notification, callback and dynamic-tool checks
also passed, including the existing real dummy-server list-change test.

### MCP connection lifecycle cohesion

Connection admission, startup, client acquisition, exit projection and
reset/removal now live together in `mcp/server_connection.go`. The server
definition, tool queries, filtering and status projection stay in `server.go`.
This separates connection transitions from catalog presentation without adding
an interface, state field, public API or worker.

Watcher characterization tests first passed against the preceding source.
They verify waiting for client retirement, rejecting an old generation or a
replaced client, recording a current failure once and allowing its status
callback to close the manager. Their synctest bubbles own and finish their
workers without sleeps or live servers. Existing process tests continue to
cover real crash recovery, restart identity and the crash budget.

A source comparison confirms all eight moved functions and the closed-channel
sentinel are unchanged, as are the retained declarations. gofmt removed only
the former inter-declaration blank separator at the new file's end. Contexts,
deadlines, errors, generation checks, callback ordering, resource registration
and shutdown policies are preserved. Watcher completion is still separate
from client retirement and process reaping; this extraction adds no join.

The full Go suite, complete MCP race suite, repository lint and fresh
real-stdio E2E passed. Focused startup, restart, callback, crash-recovery and
crash-budget tests passed alongside the new watcher characterization.

### MCP duplicate-reply dispatch

Reply dispatch could block a transport reader on a duplicate while the first
reply still occupied the pending call's one-slot channel. With an HTTP batch,
the caller cannot drain that channel until send finishes dispatching the
batch, so two replies for one ID deterministically wedged the request and
prevented a following notification from being delivered.

An in-memory regression first reproduced the blocked next message and checked
that the original reply survives. A real local HTTP regression also failed at
its response watchdog; cleanup released the old dispatcher and joined the
request, so the failing test did not leak a worker. Both pass after making
reply delivery nonblocking when the slot is full. The duplicate is ignored;
the queued reply, ID normalization, request cleanup and existing cancellation
and close behavior are preserved. No public API or wire format changes.

The full Go suite, complete MCP race suite, repository lint and fresh
real-stdio E2E passed. Focused duplicate, cancellation, pending-close and
callback checks also passed. The production change adds no worker or state.

### MCP stdio cleanup completion

The stdio waiter's leader-exit signal preceded its stderr grace,
process-group kill attempt and stdin closure. Close could therefore return
while that cleanup was still pending, including when called by the manager's
otherwise joined removal path.

A deterministic regression first reproduced the early return. The transport
now distinguishes a reaped leader from completed resource cleanup. Each
shutdown phase retains its original process-exit timeout; after observing
exit, it also waits for the waiter's existing cleanup step. Failure delivery
remains outside that completion signal. Reader callbacks are not joined, so
they can continue calling Close themselves.

A virtual-time test verifies the unchanged five-second return when a leader
never reports exit. A real shell test closes the transport from its own stderr
callback and observes exit reporting without a deadlock. A temporary compiler
overlay removing only the new cleanup wait makes the regression fail;
production source is unchanged by the probe.

This joins the waiter's cleanup attempt, not descendant reaping or arbitrary
callback completion. No public API, protocol, persisted format, dependency or
signal/escalation policy changes were introduced.

The full Go suite, including the real-stdio MCP host E2E, passed. The complete
MCP race suite, repository lint, focused lifecycle tests and documentation
format checks also passed.

### Voice worker event ownership

Voice process exit handling already rejected events from a detached worker,
but message handling did not. Six controlled-worker regressions first showed
late messages being forwarded after disposal, settling a replacement model's
load, or stopping its active stream. Messages now use the same child-identity
check as exit handling. This adds no listener, timer, dependency or protocol
field and preserves events from the current worker.

Nine Node tests cover disposal/replacement boundaries, retained event and
audio identity, audio-size limits, warm reuse, current-worker failure and
the existing load-timeout/idle-cleanup policy. They evaluate the actual manager
with controlled process and timer boundaries, without real-time delays or
exposing test-only APIs. The file is part of the normal test:unit gate.

A native Electron E2E now exercises the real preload/main/utility-worker
path using the bundled model and synthetic silence. It checks start, stop,
cancel, warm PID reuse and worker termination after quitting. The existing
renderer voice tests still cover insertion, model selection and Escape.
Microphone capture and speech-recognition quality are outside these checks.

All 64 Node unit tests, both packaging tests, typechecks and the Electron
build passed. The three renderer voice E2Es and the new native voice E2E
passed, as did repository lint and documentation format checks.
The remaining voice audit includes overlapping loads within the same
worker, payload validation and the existing unjoined disposal policy.

### Voice model catalog cohesion

Filesystem discovery and metadata validation now live in `voiceModels.ts`.
VoiceManager delegates catalog reads to its one exported function and keeps
root selection, model resolution, worker control, pending loads and timers.
The catalog owns no worker, listener, timer, cache or mutable application
state. Metadata errors still omit only the affected model or root.

Five characterization tests first passed against the preceding manager.
They cover duplicate-ID precedence, architecture/label ordering, filesystem
failures, invalid metadata, text limits/defaults and fresh snapshots. The
tests continue through the manager's public models method after extraction,
and the normal test:unit gate includes them. The 65,536-character metadata
boundary is checked with otherwise valid JSON, alongside an oversized file.

A compiler-AST comparison confirms that both moved operation bodies and
constants are unchanged after substituting the roots argument and local
helper call. All 31 retained class members are unchanged; only models now
delegates. Resolution still follows its existing path checks. No new public
desktop API, wire format, dependency or persistence behavior was introduced.

All 69 Node unit tests, typechecks, the Electron build, repository lint and
documentation format checks passed. The three renderer voice E2Es and native
Electron/WASM voice E2E passed after extraction, including worker reuse and
quit cleanup. No Go source changed in this checkpoint.

### Sidecar shutdown during failed spawn

A Sidecar stopped immediately after start could wait forever when its binary
was missing. Its normal failure handling correctly retired the connection on
error, but each stop promise listened only for exit. Failed spawns have no PID
and do not emit that exit event.

A real local subprocess regression first reproduced three simultaneous stop
calls remaining pending. Stop now also finishes for a no-PID spawn error,
clearing its hard-kill timer and removing both temporary listeners. An error
from a process with a PID still waits for exit. Existing shutdown grace,
signals, pending-call errors, retry/backoff and protocol handling are unchanged.

All 23 sidecar integration checks passed after the fix, including the new
regression. All 69 Node unit tests, typechecks and Electron compilation passed.
Native Electron checks also passed for streamed host-event ordering and
IPC isolation across macOS window recreation, followed by app shutdown.
Repository lint and documentation format checks passed. No Go source changed
in this checkpoint.

### Claude auth subprocess ownership

Claude sign-in metadata used exec.CommandContext directly in the runtime.
Cancellation killed the leader, but a child inheriting stdout/stderr could
keep Output waiting indefinitely. A Unix runtime regression first reproduced
that blocked load after runtime shutdown; its file gate releases the fixture
and joins the worker even when testing the old implementation.

The one-shot command now belongs to `claude.AuthStatus`, alongside the
integration's platform process helpers. It keeps the same executable, auth
status arguments, environment and working-directory defaults. Cancellation
uses the existing group-kill helper on Unix, and Output has the same
two-second pipe-drain bound as the long-lived Claude client. Command errors
gain wrapped context; the runtime preserves its existing sign-in error and
45-second metadata deadline. No wire, permission or persisted-format change.

A fresh real-stdio E2E starts the local stdout-holding fixture, requests deep
Claude status, closes host stdin and verifies a successful host exit with the
original cancelled-status response. Race checks passed for the cancellation
regression and the existing successful fake-Claude session/status flow.
No live Claude account, model or external provider is used.
A temporary compiler overlay restoring the previous command behavior makes
that E2E fail at its shutdown watchdog and clean up normally. The probe does
not modify production source.

The separate ownership review found comparison prefetch is already bounded
by its request context and joined locally. Its cancellation/concurrency tests
remain an explicit follow-up; no production changes were made to that path.

The full Go suite passed. After a lint-only correction to the new internal
error prefix, the cancellation regressions, successful fake-Claude flow and
fresh stdio E2E passed again. A direct helper test also verifies that wrapped
errors retain context.Canceled and that an already cancelled request produces
no output. The earlier focused race checks passed as well.
Repository lint and documentation format checks passed.

### Immutable-tree comparison ownership

`tree_compare.go` now holds immutable-tree comparison caching and bounded
prefetch. Change-list assembly and live working-tree snapshots stay in
changes.go. A private two-method input describes the directory identity and
comparison operation used by the cache; snapshot.Repo remains the production
source. This gives controlled worker tests the same consumer boundary without
substituting Git executables or changing configuration.

The two existing real-Git checks first passed against the original concrete
input. Three characterization tests then passed before moving the operation
bodies: four workers at a time, deduplicated/cached/identical pairs, forwarded
request context, waiting for cancelled work to finish, and failed-prefetch
retry through a later demand read. Tests own and release their blocked
sources, including on assertion failure, without real-time sleeps.

A source comparison confirms the moved block is unchanged apart from its two
private input types; all retained changes.go source matches after gofmt.
The 512-entry whole-cache reset, shared result slices, four-worker limit,
loop/join ordering and best-effort error handling are preserved. No timeout,
public API, wire schema, persistence format or dependency changes.

Temporary compiler overlays separately changed the worker limit, removed the
join and replaced the request context. Each probe failed its intended
behavioral assertion and exited normally, leaving production source unchanged.
The focused checks passed with the race detector. The real-stdio
TestStdioRevertAndRecover passed after extraction, including change counts,
per-file diff, undo and recovery using only its loopback model fixture.

The full Go suite, focused race checks, fresh real-stdio E2E, repository lint
and documentation format checks all passed. Production source stayed unchanged
through final verification; no desktop UI or provider code changed.

### Codex status/model cancellation ownership

A fresh AST inventory found 59 explicit goroutine launch sites across non-test
Go source, including the dummy MCP server and build-tagged files. This updates
the earlier count, while retaining the distinction between source inventory,
library-created work and a completed lifetime audit.

The caller review found deep Codex status and model reads used independent
background contexts. Four fake-CLI regressions first reproduced calls
surviving runtime cancellation during initialization and during account/model
RPC reads. Cleanup releases each fixture gate, joins the caller and closes
the manager afterwards, so a failing startup case cannot leave a late client.

Both lookups now inherit the runtime metadata context with their existing
45-second timeout. No deadline, cache, manager reset, protocol or persistence
policy changed. Tests verify cancelled startup, unchanged failure results and
an established shared client remaining live and usable after a cancelled
metadata read. Existing successful status/model/thinking checks still pass.

Two real-stdio E2E cases reuse the runtime's fake app-server, withhold its
initialize reply, request status or thinking levels and close host stdin.
They verify successful host exit and the existing cancelled-status/empty-level
response shapes. No model turn, real Codex CLI or external provider is used.
The four cancellation cases and normal metadata checks also passed with the
race detector.

The review separately identified skill/saved-thread read contexts and
import/delete/rewind operations for follow-up. Interrupt processing uses an
independent timeout to stop work after its turn context has been cancelled;
it was retained. Manager startup/Close success races remain an explicit audit
item rather than being treated as solved by request-context propagation.

The full Go suite, focused race checks, both fresh real-stdio E2E cases,
repository lint and documentation format checks passed. Production source
remained unchanged during final verification.

### Codex skill and saved-thread read cancellation

The same caller audit found two additional read-only lookups using independent
background contexts: skill discovery for the composer and saved-thread listing.
Four more fake-CLI cases first reproduced the cancellation gap during startup
and pending skills/list or thread/list replies. Both reads now inherit the
runtime metadata context, preserving their respective 30- and 60-second
deadlines, result filtering, pagination and failure handling.

The shared lifecycle test now covers eight cases across status, models, skills
and threads, including continued use of an established client after a cancelled
read. Successful skill filtering and imported-thread labeling tests passed.
The expanded real-stdio E2E verifies all four read entry points complete during
host shutdown: status/thinking retain their result shapes, while skills/thread
errors retain their existing top-level RPC shape. All use the same local fake
app-server and start no model turn.

Import, deletion, rewind and turn-interrupt contexts remain unchanged. They
include mutations or work that follows turn cancellation and need their own
operation-specific audit rather than a blanket context replacement.

The full Go suite, all eight lifecycle cases and normal read checks under the
race detector, four fresh real-stdio E2E cases, repository lint and
documentation format checks passed. Production source remained unchanged
during final verification.

### Codex question publication and warning-test synchronization

A broader race-enabled Codex run exposed a question-registration gap in the
existing `codexRun.ask`: it published the running card before `AskTool.Call`
registered the answer wait. A deterministic regression answers or dismisses
synchronously from publication, without sleeps or registry polling. Both cases
failed against that ordering. Codex now uses the existing `CallReady` callback,
as Claude already does, so the wait exists before the card is published.
The regression also checks the answer/dismissal result, terminal card state
and removal of the pending wait. No worker or new question API was introduced.

The same broad run exposed an independent warning-test assumption: initialize's
reply can wake the turn before the reader has consumed both subsequent global
notices. The test now completes a metadata round trip before starting its first
turn, establishing its stated precondition that both notices have arrived.
Production warning queuing and delivery timing are unchanged.

Five race-detector repetitions passed for the immediate-response regression,
normal Codex and MCP questions, their dismissal paths and the warning test.
Fresh real-stdio E2E cases answer or dismiss a fake-CLI question through the
public RPCs, verify the persisted turn outcome and exit the host successfully.

### Codex live and saved event projection

`runtime/codex_events.go` now holds the runtime event/item handlers, tool-card
state and chunk/transcript delivery methods. Both live turns and saved-history
replay retain those same methods. The pure adapter still translates cards;
process startup, streaming, interruption, steering and approval requests remain
with their existing owners. No queue, worker, timeout or public API was added.
All 16 extracted declarations match the previous source byte-for-byte, and
the retained `codex.go` matches its previous source after removing those blocks
and formatting.

Characterization passed before extraction for partial text completed by a full
item, repeated completion, consecutive messages, reasoning summaries, streamed
command output, a late previous-turn completion and matching live/saved rows.
A new real-stdio E2E also passed before extraction: a fresh host streams a
fake Codex turn, persists its thinking/text/tool rows, exits successfully and
returns identical history after restart. The existing metadata E2E shares
the fake-CLI build fixture; no installed CLI or external model is used.

After the question fix and warning-test synchronization, the full Go suite,
broad Codex race check, all three fresh real-stdio E2E tests (including their
question and metadata subcases), repository lint and documentation format
check passed. Production source stayed unchanged during final verification.
No renderer or excluded provider source changed; the full Playwright suite
was not repeated for this Go-only checkpoint.

### Codex manager startup publication after Close

The manager's existing nonblocking Close contract is retained: it must not wait
for another caller's slow initialize request, and it remains reusable. A gated
Unix fake-CLI regression first showed a successful initialize reply arriving
after Close could publish a new live client. The manager now snapshots its
startup generation before process acquisition; Close advances that generation
under the same mutex used to install clients. A stale successful startup
retires its client outside the mutex and returns `ErrClosed`.

The regression observes initialization waiting, requires Close to return before
the reply, then releases startup and joins its caller. It checks that no live
client was installed, the discarded process exits and the same manager can
immediately start a replacement that answers an RPC. Existing failed-start
backoff and nonblocking Close tests passed alongside it for five race-detector
repetitions. No worker, public API, cache policy or timeout was added or changed.

Close still does not cancel or join startup I/O; that caller retains its context
and existing initialization bounds. Queued callers and runtime shutdown
interleavings need further review, as the resource map records.

The full Go suite, complete Codex package race check, selected runtime metadata,
chat and discovery race checks, fresh real-stdio E2E and repository lint passed.
Linux and Windows Codex test binaries compiled successfully; neither cross-built
binary was executed. Production source remained unchanged during final checks.
Documentation was reviewed separately and `git diff --check` passed; Markdown
remains excluded from the desktop Prettier gate. No renderer, wire format,
persisted format or excluded provider source changed.

### Codex queued startup cancellation

The startup mutex prevented a queued caller from observing its own context until
another caller finished initialization. Gated Unix regressions first reproduced
that delay for cancellation, deadline expiry and a zero-value manager. Startup
admission now uses one per-manager token: a waiter selects between admission and
its own context, and an admitted caller releases the token on return. A second
context check handles cancellation racing token release. Gate creation remains
under the manager mutex, preserving usable zero-value managers.

Tests keep an independent initialization pending while a waiter cancels or
times out, then require the owner and a valid caller to share one usable
app-server after initialization completes. Cleanup releases the fixture gate,
cancels and joins every caller, and closes all returned clients before closing
the manager, including when a regression produces more than one client.
The prior late-start/Close regression shares the same gated CLI fixture.

The manager regressions passed five race-detector repetitions. No worker,
timer, public API or dependency was added; existing startup bounds, caches,
failed-start backoff, nonblocking Close and startup-generation checks remain.
Close still does not cancel or join the active initializer's I/O; this change
lets independent queued callers leave their wait.

The final full Go suite, complete Codex package race check, focused runtime
race checks, fresh real-stdio E2E and repository lint passed. Linux and Windows
test binaries compiled successfully without being executed. Production source
stayed unchanged during verification. Documentation was reviewed separately
and `git diff --check` passed. No renderer, protocol, persisted format or
excluded provider source changed; the full Playwright suite was not repeated
for this Go-only checkpoint.

### Shared external-agent entry points

Shared CLI selection, session creation/view and turn dispatch now live in
`runtime/harness.go`. These four functions serve both Codex and Claude; they
previously lived in the agent-specific files. The Claude file no longer imports
Codex, and the Codex file no longer imports worktree creation or session views.
The runtime package's overall import set remains unchanged.

Source comparison verifies all four function bodies unchanged and both retained
files unchanged after removing the moved blocks and their unused imports.
The session-creation comment now describes either external agent. No public
API, context, timeout, storage or turn-processing policy changed.

Ten characterization cases passed before extraction: both agents' plain and
worktree sessions retain their normalized model, workspace and durable metadata;
unavailable or unregistered agents fail before creating sessions or worktrees.
A new fresh-host Claude E2E also passed before extraction, including two streamed
turns and identical history after host restart. Codex's existing real-stdio chat
and question checks passed alongside it. Their graceful-shutdown fixture helper
now lives with `startLiveHost` under the shared name `stopLiveHost`, preserving
its exit checks and deadline.

After import cleanup, the final full Go suite, focused race checks for both
agents and the shared session cases, fresh real-stdio E2E and repository lint
passed. The E2E run includes both agents' chat persistence, worktree lifecycle,
questions and metadata shutdown. Production source stayed unchanged during
final verification. Documentation was reviewed separately and `git diff --check`
passed. No renderer, protocol, persisted format or excluded provider source
changed; the full Playwright suite was not repeated for this Go-only checkpoint.

### Stateless adapter selection and shared history/question routing

The private adapter map had two entries, no writers and no runtime registration
API. Both constructors return empty adapter values with no state or I/O. A
switch in `runtime/harness.go` now selects those same concrete values, preserving
exact-name matching and nil for unrecognized names without a mutable global.
The public asynchronous-answer method and shared history annotation moved there
from `codex_adapt.go`; their bodies and the remaining Codex methods match the
previous source. The existing shared entry points and both adapter
implementations are unchanged.

Characterization passed before replacement for both reply formats, Codex card
settlement and display text, Claude's history passthrough, unchanged supplied
rows, unknown names and native sessions. New real-stdio E2E cases also passed
before replacement: an idle answer starts a new turn, a live answer steers its
current turn, and both preserve answered-card history and quoted reply display.
All use the local fake CLI. The adapter contract now documents the existing
ability to reuse an input slice when no annotation is needed.

The final full Go suite, both adapter packages under the race detector, targeted
runtime race checks (including indexed history), fresh real-stdio E2E and
repository lint passed. Production source stayed unchanged during verification.
Documentation was reviewed separately and `git diff --check` passed. No public
API shape, wire format, persisted format, renderer or excluded provider source
changed. The full Playwright suite was not repeated for this Go-only checkpoint.

### Native Electron startup catalog isolation

The renderer refreshes the configured default provider's catalog on boot.
Temporary data and an in-memory keystore alone did not make the native specs
local: an empty data directory still selected a shipped provider before the
spec could configure a loopback provider through IPC. The native voice, IPC,
streaming and website-bounds specs now seed a synthetic local default before
launch. Catalog-only specs own a loopback server through Electron teardown;
the streaming spec uses its existing local server. Both website-bounds specs
also clean up if launch fails, and all new catalog resources close before
their temporary directories are removed. Production provider configuration
and implementations are unchanged.

All eight focused Playwright checks passed: five native Electron cases and
three renderer voice cases. The voice case explicitly waits for the local
startup catalog, then exercises real bundled WASM loading, synthetic silence,
stop/cancel, warm PID reuse and exit after app quit. TypeScript checking,
repository lint, fresh sidecar/Electron builds and the renderer production
build passed. No live-agent or paid-model test was enabled. Documentation was
reviewed separately and `git diff --check` passed. The full Playwright suite
was not repeated for this fixture-only milestone.

### Voice load timeout and retry ownership

A model-load timeout previously rejected its caller while leaving the same
worker reusable. Its asynchronous initialization could still emit `ready`,
transcript lines or errors after failure and settle a later retry. A failed
warm reload could also keep audio forwarding active. Four controlled-worker
regressions failed before the fix: cold and warm timeout isolation, and stale
ready/error delivery during retry.

The timeout now marks that worker unusable and stops forwarding audio. Its
late messages are ignored; a retry retires it before creating a replacement.
Without a retry, the existing five-minute idle deadline still owns cleanup.
One private retirement method centralizes detachment before shutdown/kill
for retry, idle unloading and disposal. The 30-second load timeout, error
text, idle deadline, successful warm reuse, worker messages and public APIs
are unchanged. Payload validation, non-timeout stream/event correlation and
joining worker exit remain separate audit items.

All 13 voice-manager checks passed, as did all 73 desktop unit checks, both
build-helper checks, TypeScript checking, repository lint and fresh Electron,
renderer and sidecar builds. Eight focused E2E checks passed, including the
real bundled WASM worker through preload/main, warm PID reuse and worker exit
after app quit. The native path uses synthetic silence; it does not force a
30-second timeout, capture a microphone or verify recognition accuracy. Go
sources are unchanged; the full Go suite last passed at the preceding harness
checkpoint, and the full Playwright suite was not repeated here. Documentation
was reviewed separately and `git diff --check` passed. Excluded provider source
and configuration are unchanged, and no live-agent or paid-model test was
enabled.

### Codex history cancellation at the persistence boundary

Runtime cancellation already stopped pending Codex history RPCs, but a read
that had completed could wait for the undo lock or persistence gate and then
write history/checkpoints after shutdown returned. Four fake-CLI regressions
reproduced that sequence, covering both lock boundaries with runtime
cancellation and full shutdown. They also observed a late session refresh.
Each test releases its held lock and joins the actual open-sync worker during
cleanup, including on failure.

Codex sync now checks runtime cancellation inside the persistence gate before
recovery or any transcript/checkpoint mutation. The guard uses the runtime
context; the existing 15-second deadline continues to bound remote reads.
Lock order, successful
reconciliation, wire formats and stored data shapes are unchanged. The change
does not interrupt a held lock, join open-sync workers during shutdown or abort
a commit already past the cancellation check. Claude file-sync admission and
completion remain separate audit work.

The four regression cases and existing cancellation, successful refresh,
external rewind and immediate-delete checks passed three repetitions under
the race detector. Additional race checks passed for turn-owned refresh,
compaction/reopen and running-turn protection. The final full Go suite passed,
including freshly built real-stdio host E2E, and repository lint passed.
Production source stayed unchanged during final verification. No desktop
source changed after the preceding eight focused E2E checks; the full
Playwright suite was not repeated for this Go-only milestone. Documentation
was reviewed separately and `git diff --check` passed. Excluded provider source
and configuration are unchanged; live-agent/paid-model opt-ins were disabled.
The broader goal remains in progress.

### Shared refresh coordination and Claude file reconciliation

`runtime/session_sync.go` now owns shared linked-history selection and
background result delivery. The open-sync owner retains only coalescing,
worker completion and the bounded deletion wait. Claude's stored-entry
projection and reconciliation moved from its import/discovery file into
`claude_sync.go`, reducing `claude_sessions.go` from 346 to 217 lines. The
four moved functions and all 15 retained function declarations match the
preceding source exactly; the import union is unchanged. Existing lock order,
timeouts, error/log strings, checkpoints and public APIs are preserved.

Characterization passed before extraction for unlinked/unknown-agent no-ops,
missing history, running-turn precedence, Claude file updates and checkpoint
reuse, preserved user display/attachments/stats, reverted history, source
failures and live-client ownership. A new real-stdio host E2E also passed
before extraction: import a local Claude transcript with both agent binaries
unavailable, update the file, refresh through RPC, then verify identical
history and checkpoint reuse after host restart. All inputs and host data
belong to the fixture; no model service is needed. The protocol documentation
now describes the existing Claude support, with a matching method-table
comment and no registration or wire change.

The new runtime cases passed three repetitions under the race detector before
extraction. Afterward, the focused refresh/discovery/cancellation/delete race
checks and repository lint passed. The final full Go suite passed, including
freshly built real-stdio E2E. Separate fresh E2E checks passed for Codex and
Claude chat persistence, Claude file sync/restart and protocol registration.
All affected runtime function declarations remain unchanged, and the RPC
table change is a comment only. Documentation was reviewed separately and
`git diff --check` passed. No renderer, stored format, excluded provider source
or provider configuration changed; live opt-ins were disabled. The full
Playwright suite was not repeated for this Go-only extraction. The broader
goal remains in progress.

### Claude cancellation before process admission

The metadata-cache audit found that `claude.Start` used its caller context for
the initialization RPC only, so a completed context still reached process
execution. Two invalid-image regressions reproduced attempted execution for
an already-cancelled context and an expired deadline. The invalid executable
makes that admission observable without depending on a child writing a marker
before shutdown can kill it.

Startup now checks the initialization context after the existing executable
and workspace validation and before pipe/process acquisition. It returns the
same wrapped initialization cancellation/deadline error. Executable lookup and
workspace error precedence are preserved. A separate fake-CLI regression
confirms that successful initialization retains its independent process
lifetime: cancelling the initialization context still permits a later control
request and turn. Runtime cache cases preserve already-cached status after
cancellation/full shutdown while refusing a cold command-process launch.

The complete Claude client suite passed under the race detector. Runtime race
checks for the cache boundary, inherited auth output, live-client ownership and
multi-turn reuse passed three repetitions. The new admission, validation and
initialization-lifetime cases also passed three race repetitions after making
the executable-error assertion platform independent. The full Go suite,
including fresh real-stdio host E2E, and repository lint passed. Production
source stayed unchanged during final verification. Documentation was reviewed
separately and `git diff --check` passed. No desktop, wire, persisted-format,
excluded-provider or provider-configuration change was made; live opt-ins were
disabled and the full Playwright suite was not repeated. Cache/warm-up worker
joining and cancellation racing the actual fork remain separate audit work;
no new lifetime policy or worker was introduced. The broader goal remains in
progress.

### Claude catalog cohesion and cache behavior

`runtime/claude_catalog.go` now owns status/model discovery, command metadata,
the catalog state, TTLs, loaders and warm-up scheduling. They were split
between the turn runner and saved-session import/discovery file. The latter
now has 178 lines, and the focused catalog module has 128. All 18 affected
function declarations match the preceding source exactly, as do the catalog
state, command JSON tags and TTLs; the import union is unchanged. The move
adds no abstraction, cache, worker or cancellation policy.

Characterization passed before extraction. Fake-CLI cases cover shallow/deep
status, sign-in/model/effort/permission metadata, successful status caching,
uncached auth failures, per-folder command caching, retry after failure and
the empty-folder fallback. A virtual-time case covers the exact expiry
boundary and eight stale readers returning the old value while one refresh
is blocked. Failed-refresh invalidation now waits for worker completion in
virtual time, replacing a callback signal followed by a real sleep. The
existing first-load and stale-value tests remain in place.

A new fresh real-stdio E2E queries status, folder commands and effort levels
through the production RPC table, including repeat reads, and checks that
they leave no turns or chat/turn events. The existing Claude chat persistence
E2E shares its fake-CLI builder and also passed. The catalog/cache cases passed
five race repetitions before extraction; focused cache, auth, discovery,
session-sync and chat-reuse race checks and repository lint passed after it.
A temporary compiler overlay disabled refresh coalescing; the new test failed
with eight refreshes instead of one and completed cleanup normally. The
overlay changed no worktree source. The full Go suite passed, including fresh
real-stdio host E2E. Production
source stayed unchanged during final verification. Documentation was reviewed
separately and `git diff --check` passed. No renderer, public API, wire format,
persisted format, excluded provider source or provider configuration changed.
Live opt-ins were disabled; the full Playwright suite was not repeated for
this Go-only extraction. Catalog warm-up and stale-refresh joins remain open
audit work, and the broader goal remains in progress.

### Claude scheduled warm-up ownership and shutdown joining

The catalog's private `claudeWarmups` owner now registers scheduled callers
before launching them. Admission and closure share a mutex; closing seals the
owner before waiting for all admitted workers' deferred completion. Runtime
shutdown cancels metadata and runs its existing bounded hub shutdown before
joining these callers, then continues closing integrations. The owner's lock
is not held during a load or join; the cache retains its first-load serialization. The
owner has a usable zero value and refuses cancelled or late work.

The tests first ran with the original untracked launch retained behind the
new boundary. Four cases failed: close returned before cleanup, late/cancelled
work was admitted, start/close raced past active work, and full-runtime
shutdown returned before a cancelled warm-up finished. After the join was
implemented, the owner, full-runtime, catalog, auth, discovery, file-sync and
multi-turn cases passed three repetitions under the race detector. The
isolated runtime fixture explicitly closes the separate search-index handle;
its app-lifetime disposal remains an open audit item.

A new real-stdio E2E reopens a linked Claude session to trigger the public
warm-up path, stalls auth, closes stdin and verifies successful host exit and
auth-leader reaping. It shares the bounded file-gated fixture with the
foreground auth-status case, preserving the response assertion there. The
PID marker is read only once its complete line is present. Catalog/query and
chat-persistence E2E and repository lint also passed. Review added an active-turn
case: it failed when the warm-up join preceded hub shutdown, then passed when
the existing bounded hub shutdown remained first. This keeps warm-up cleanup
from delaying active-turn cancellation. The focused race checks passed three
repetitions again. The final full Go suite, including fresh real-stdio E2E,
and repository lint passed. Production source stayed unchanged during final
verification. Documentation was reviewed separately and `git diff --check`
passed. No desktop, wire, persisted-format, excluded-provider or provider
configuration change was made; live opt-ins were disabled. The full Playwright
suite was not repeated for this Go-only milestone.

Cache hits, invalidation, model/command fields, 45-second loader deadlines,
CLI shutdown grace periods and error strings are unchanged. This joins
scheduled warm-up callers, not the independent stale-cache refresh workers or
every foreground metadata request. No worker, public API, protocol field or
dependency was added; the existing launch now has an explicit owner.
The broader goal remains in progress.

### Session-search index acquisition and failed-schema cleanup

Index construction previously published its database before initializing the
schema. When initialization failed, cache repair could overwrite that handle
with a second pool, leaving the first pool and its database/sql opener alive.
Connection setup now retains local ownership until ping and schema setup both
succeed. A schema failure closes the failed pool before retrying; the original
schema error still takes precedence over cleanup errors. The private schema
initializer accepts its concrete database dependency explicitly.

Two schema-failure regressions initially failed against the old publication
ordering. Their isolated virtual-time bubbles also require library-created
opener goroutines to exit, so simply clearing the field would not satisfy the
cleanup contract. A public `Open` regression exercises successful cache repair,
index replacement and search, then closes the returned pool and checks both
acquisitions are released. Schema SQL, version, error strings and the existing
cache deletion/retry policy are unchanged.

The new real-stdio E2E seeds an invalid schema and a saved conversation, starts
a fresh host, then drives `session_search` through a loopback fake model. It
asserts the saved session and snippet are returned with source `fts`, the
native turn completes and the host exits successfully. The E2E passed; schema
cleanup, indexed search, runtime freshness and concurrent-search regressions
also passed three repetitions under the race detector. Runtime search-index
disposal remains an open audit item; no turn-shutdown ordering or search
fallback behavior was changed. The full Go suite and repository lint passed
with production source unchanged during final verification. Live opt-ins were
disabled; fixtures used temporary data and a loopback model. Documentation was
reviewed separately and `git diff --check` passed. The full Playwright suite
was not repeated for these Go-only changes. No dependency, public API, wire
format, persisted format, excluded-provider implementation or provider
configuration changed. The broader goal remains in progress.

### Claude history cancellation at the persistence boundary

Claude file reconciliation now checks runtime cancellation after acquiring the
session persistence gate and before reloading or mutating local history or its
checkpoint. An open-session refresh previously could read external history,
survive runtime cancellation and overwrite local history after shutdown returned. The guard
matches the existing Codex commit boundary while preserving normal projection,
metadata reconciliation, checkpoint format, lock order and file-read behavior.

Four new background-open regressions hold the gate across runtime cancellation
or full shutdown, with and without a saved checkpoint. All four initially
failed on changed history, checkpoint creation/replacement and refresh delivery.
They pass with the guard, along with three race-enabled repetitions of linked
history, running-turn precedence, source errors, live-client ownership, open
coalescing, lock-boundary cancellation and stalled Codex-read coverage.

A Unix real-stdio E2E keeps a Claude transcript FIFO open while a native turn
streams from a loopback fake model. Closing stdin stops the native turn, which
proves runtime cancellation happened before the test releases file EOF. The
sync request then returns cancellation, preserves the saved conversation and
checkpoint and lets the host exit successfully. The new E2E and the existing
file-sync/restart E2E passed. A temporary compiler overlay of the old source
made the new E2E fail on a successful sync response and both late writes;
working production files were not changed by that check.

The full Go suite and repository lint passed with production code unchanged
during final verification. Live opt-ins were disabled; fixtures used temporary
data and a loopback model. Documentation was reviewed separately and
`git diff --check` passed. The full Playwright suite was not repeated for these
Go-only changes. No dependency, provider implementation/configuration or wire
format changed. Shutdown still returns with open-sync work waiting on held
locks; file I/O, worker admission/joining and commits already past the
cancellation check remain open audit items. The broader goal remains in progress.

### Open-session refresh admission after cancellation

The per-runtime refresh owner now receives the runtime context explicitly and
checks it under its map lock before registering or launching work. Opening a
cached linked chat after cancellation or shutdown still succeeds; it no longer
starts another external-history read. Two held-gate regressions first failed
because both paths admitted a late worker. They now pass and preserve the
cached session identity, harness, workspace and conversation.

A virtual-time owner regression checks that a refused callback neither runs
nor creates a deletion wait, and that a later live-context caller can still
use the same owner. Existing coalescing, runtime isolation, completion and
20-second deletion-timeout tests retain their assertions with an explicit live
context. These tests and the linked-history, cancellation and deletion cases
passed three race-enabled repetitions. Already admitted work retains its
original cancellation and completion behavior; no shutdown join was added.

The real-stdio file-history E2E now reopens an existing session after an
external update, waits for its background refresh, verifies the updated history
and checks persisted history/checkpoint reuse after restarting the host. It
and the file-read/shutdown E2E passed; both use temporary data, and the shutdown
fixture uses a loopback model. The full Go suite and repository lint passed
with production source unchanged during final verification and live opt-ins
disabled. Documentation was reviewed separately and `git diff --check` passed.
The full Playwright suite was not repeated for these Go-only changes. No
dependency, provider implementation/configuration, public API or wire format
changed. Worker joining, start/cancel interleavings, file I/O and commits already
past their cancellation boundary remain audit items. The broader goal is in progress.

### Dispatcher stop-helper ownership at EOF

The dispatcher now accounts for accepted session-stop helpers in the same
completion group as its pool workers. Admission registers the helper under
the mutex that seals `close`, before launching it. If close wins that race,
dispatch returns the existing shutdown error for the request. The stop count,
start gate, asynchronous request-loop handoff, worker limits and response
payloads keep their existing roles and ordering.

Four virtual-time regressions initially failed: close returned before a held
stop finished, its grace wait ignored the helper, a closed dispatcher admitted
another helper, and close raced past admitted stops. They pass with the new
accounting, along with three race-enabled repetitions of the dispatcher suite.
The timeout test retains its full 20-second virtual grace, leaves held work
running, checks repeated close still returns immediately, then releases work
and joins the remaining completion waiter through the test bubble.

A real-stdio E2E starts a native turn against a loopback fake model, sends 64
session stops and closes stdin. It checks successful host exit, one successful
boolean response per request and a stopped turn before exit. This and the
existing stop/shutdown-persistence E2E passed with temporary data. Dispatch
documentation now describes the asynchronous stop path and the existing
worker-pool policy for `resources`; no RPC registration or wire format changed.

The full Go suite and repository lint passed with production source unchanged
during final verification. Live opt-ins were disabled; fixtures used temporary
data and a loopback fake model. Documentation was reviewed separately and
`git diff --check` passed. The full Playwright suite was not repeated for these
Go-only changes. No dependency, provider implementation or provider
configuration changed. Signal-driven exit, other inline admission races and
blocked output remain audit items; queue-refusal output can still block before
the grace wait starts. The broader goal remains in progress.

### IDE RPC decoding and delegation cohesion

The ten IDE handlers now live in `cmd/agent-host/methods_ide.go`; the central
registry contains direct named-function references. Each handler keeps its
existing `AgentRuntime`/`args` signature and body. A temporary Go AST check
verified all 130 method entries, all ten moved signatures and bodies, unchanged
non-IDE registry expressions and the same union of import dependencies before
writing the extraction. No registry merge, initialization layer or interface
was introduced.

Characterization tests passed before the move because this is a structural
refactor. They cover missing/null content, malformed JSON, arrays and wrong
field types being refused before runtime access, with wrapped JSON error causes
preserved. A new real-stdio editing/recovery journey exercises every moved
handler: file reads and statuses, search, Explorer flags/filtering, empty
diagnostic buffers, raw layout/draft persistence, explicit empty-file saves,
stale-save refusal and restart recovery. Fixtures use temporary data and an
unknown file extension to keep language servers unavailable. Legacy wrong-type
Explorer flags and unknown layout/save fields remain accepted as before.

After extraction, these tests, the existing file RPC E2E and registry/run-class
coverage passed under the race detector. The full Go suite and repository lint
passed with production source unchanged during final verification. Live opt-ins
were disabled. Documentation was reviewed separately and `git diff --check`
passed. The full Playwright suite was not repeated for these Go-only changes.
No dependency, provider implementation/configuration, wire format or persisted
format changed; downstream runtime validation and other RPC domains remain
separate audit work. The broader goal is in progress.

### Host-owned RPC registry and terminal capability

`main` now creates the terminal hub, constructs its registry with
`newMethods(hub)` and supplies that table to dispatch. `runHandler` receives the
registry explicitly. The four terminal handlers bind their supplied hub, and
the same hub is passed to signal handling and retained by EOF cleanup. The
production global registry and global terminal hub are gone. Shared unary
fixtures retain a test-only registry so existing handler characterizations
can keep their setup/restore pattern.

With the existing global bindings retained behind the new constructor seams,
three ownership tests failed on registry aliasing, ignored dispatcher arguments
and terminal input reaching the unrelated global hub. They now pass and verify
two independent registries, explicit dispatcher routing, separate input buffers
for identical session/terminal IDs and unchanged wrong-session errors. These
and the dispatcher lifecycle, ordering and registry/run-class checks passed
three repetitions under the race detector.

A read-only AST check compared all 130 registry entries with `867b0f4` after only
substituting the injected terminal receiver. It also verified unchanged imports,
all nine terminal functions and the handler-execution body. The large registry
diff is its existing literal moving inside a factory, with its original handler
signatures, decoding, runtime calls and return values retained. No registry
merge, interface layer or dependency was introduced.

Real-stdio PTY, EOF/SIGTERM terminal cleanup, signal persistence, stop-response
and IDE recovery E2E passed. Terminal fixtures ignore PTY hangup so pipe closure
alone cannot satisfy the new shutdown tests. The full Go suite and repository
lint passed with production source unchanged during final verification. Live
opt-ins were disabled; fixtures used temporary data and local processes/models.
Documentation was reviewed separately and `git diff --check` passed. The full
Playwright suite was not repeated for these Go-only changes. No provider
implementation/configuration, wire format or persisted format changed. Existing
terminal limits, direct output, close timing and group signaling remain; other
global state and lifecycle edges remain audit work. The broader goal is active.

### Unified RPC handler and scheduling declarations

Each host registry entry now contains a registration record (`rpcMethod`):
its handler, run class and turn-start flag. Dispatch, queued-lane continuation and stop-generation
checks read that metadata from the same host-owned entry. The separate global
`methodClass` and `startsTurn` maps are removed. Missing execution policy is
represented by reserved zero; registration checks reject that value, unknown
classes, nil handlers and turn-start methods outside a session lane. No
registration merge or new dispatch layer was added.

A five-case virtual-time characterization passed before consolidation and
afterward: inline handlers retain their synchronous request-loop behavior,
while read/session/global/long handlers release their caller before a held
handler completes. A temporary Go AST migration verified all 130 unchanged
handler expressions and named run classes, plus all three unchanged turn-start
flags before writing. The execution class's private ordinal values are not
part of the wire or persistence contract; named dispatch branches retain their
existing meaning.

Existing ordering, control responsiveness, queue bounds, stop, ownership,
decoding and registry coverage passed three race-enabled repetitions. Test
fixtures now install one complete registration and preserve its metadata when
substituting a handler. The registration check retains coverage for every
documented method and quick controls, with no second declaration to drift.
The full Go suite, including host E2Es, and repository lint passed with
production source unchanged during final verification. Live opt-ins were
disabled. Documentation was reviewed separately and `git diff --check` passed.
The full Playwright suite was not repeated for these Go-only changes. No
dependency, provider implementation/configuration, wire format, persisted
format or worker limit changed. Other runtime and lifecycle work remains open;
the broader goal is active.

### Host-owned JSONL serialization and notice delivery

`main` now constructs one `protocolOutput` with stdout and supplies it to the
dispatcher, oversized-request responses and all event sinks, including the
terminal hub. The output instance owns the shared frame mutex and notice
outbox; production global output functions, `stdoutMu` and `notices` are
removed. The writer's lifetime stays with the caller. Existing stdout capture
indirection remains confined to test fixtures.

The outbox moved unchanged to `outbox.go`. A read-only source comparison
verified the complete queue implementation, request/response types, response
encoder, handler execution and error logging against the preceding commit.
Serialization still marshals outside the lock, appends one newline and makes
one best-effort write. Direct output retains backpressure; queued state notices
retain their publication order and on-demand drainer. No retry, queue limit,
timeout or cross-producer ordering policy was introduced.

Four output tests cover independent writers, unchanged encoding/fallback,
concurrent frame integrity and notice order, blocked-stream isolation,
nonblocking notice publication and unchanged failed-write behavior. These and
the existing encoding/outbox/state-event tests passed three race-enabled
repetitions. A temporary compiler overlay removing the frame lock made the
concurrency test fail on data races and corrupted JSONL; the working production
source was not changed by that check.

The full Go suite, including real-host stdio E2Es, and repository lint passed
with production source unchanged during final verification. Live opt-ins were
disabled. Documentation was reviewed separately and `git diff --check` passed.
The full Playwright suite was not repeated for this Go-only change. EOF still
flushes notices after runtime/dispatcher shutdown; that flush is unbounded,
and signal exit adds no flush or join. Blocked stdout and queue growth remain
audit items. No provider implementation/configuration, dependency, wire format
or persisted format changed. The broader goal remains active.

### MCP RPC decoding and delegation cohesion

The nine MCP handlers now live in `methods_mcp.go`, with direct function
references in the single central registry. Request decoding and MCP-specific
snippet parsing no longer live inside the registration literal. Their shared
handler signature, runtime ownership and execution classes are unchanged; no
registry merge or additional abstraction was introduced.

Characterization tests were added and passed before extraction. They cover
typed `mcpAdd` decoding failures before runtime access, retained JSON error
causes, empty/null/default inputs reaching the existing validation without
creating a config file, and lenient `mcpParse` text access with unchanged
errors and successful parsing. Unknown fields remain accepted. Existing
runtime-backed parse/add/replacement tests and the real-host MCP
reconfigure/remove/shutdown E2E also passed before the move.

A temporary Go AST migration verified all 130 registrations and scheduling
policies, all nine identical moved signatures/bodies and the unchanged import
dependency set before writing. The new characterization tests, existing MCP
handler/event tests, registry check and real-host MCP E2E passed three
race-enabled repetitions afterward. The full Go suite, including host E2Es,
and repository lint passed with production source unchanged during final
verification. Live opt-ins were disabled and fixtures remained local.
Documentation was reviewed separately and `git diff --check` passed. The full
Playwright suite was not repeated for this Go-only change. No provider
implementation/configuration, wire format, persisted format, dependency or
server lifecycle policy changed. The broader goal remains active.

### Terminal startup publication across close-all

Terminal startup released the hub lock while spawning its PTY, then registered
the process afterward. A concurrent close-all could see no entry and return,
leaving that admitted process outside its cleanup pass. A new Unix regression
holds publication after launching a real fixture process, runs close-all and
then releases startup. It initially failed because no terminal exit followed.
The fixture is independently killed and reaped during failed-test cleanup.

The terminal constructor now initializes a per-hub PTY launcher, retaining
`pty.StartWithSize` in production and allowing that launch boundary to be held
in tests. Admission records the hub's close generation under its existing
mutex; close-all advances it before signaling registered processes. Publication
also applies the same best-effort termination when its admitted generation is
older. The existing reader still owns PTY closure, process waiting, entry
removal and exit delivery. No goroutine, new wire error or permanent admission
seal was added; the racing start retains its terminal-ID response.

Existing terminal checks passed before the fix. The new regression, a fresh
start after close-all, blocked-output and PTY/input tests, and real-host
EOF/SIGTERM terminal cleanup passed three race-enabled repetitions afterward.
The full Go suite, including host E2Es, and repository lint passed with
production source unchanged during final verification. Live opt-ins were
disabled and fixtures stayed local. Documentation was reviewed separately and
`git diff --check` passed. The full Playwright suite was not repeated for this
Go-only change. Direct output backpressure, group signaling and the unjoined
close policy remain unchanged. A launch must return for late cleanup to run;
capacity admission, job-control groups and signal-exit timing remain audit
work. No provider implementation/configuration, dependency, wire shape or
persisted format changed. The broader goal remains active.

### Terminal capacity admission during spawn

The hub previously counted only published entries before releasing its lock
to spawn. Held-launch regressions first demonstrated that another call reached
the PTY launcher past the global or per-session limit; the global case uses a
different session, matching the dispatcher's concurrent-session path. Existing
sequential capacity behavior passed separate real-PTY checks before the fix.

The constructor now initializes per-session starting counts. Admission counts
published entries and reserved starts under the same mutex, preserving the
32-total/8-per-session limits and global-before-session error precedence. A
failed launch releases its reservation; success removes it and installs the
entry in one locked transition. Empty counters are deleted. PTY creation and
UUID generation remain outside the lock, and the prior close-generation guard
still covers publication after close-all. No worker, launch serialization or
shutdown join was introduced.

Capacity tests cover held starts, unchanged refusal messages, another session
retaining capacity, failure release and successful publication without an
extra slot. Stand-ins fill most slots so the real-PTY checks need only two
fixture processes at a time. These tests and the existing terminal input,
startup/close-all, blocked-output, protocol and real-host EOF/SIGTERM checks
passed three race-enabled repetitions. The full Go suite, including host
E2Es, and repository lint passed with production source unchanged during final
verification. Live opt-ins were disabled. Documentation was reviewed
separately and `git diff --check` passed. The full Playwright suite was not
repeated for this Go-only change. No provider implementation/configuration,
wire shape, persisted format, dependency or close/join policy changed. Other
lifecycle work remains open and the broader goal is active.

### Codex manager fixture shell isolation

The full local gate exposed a manager startup fixture missing its five-second
initialize-readiness deadline. Although the app-server executable was a fake
absolute script, its environment still consulted the real login-shell PATH
resolver, whose own timeout is five seconds. A temporary compiler overlay
substituting a deliberately slow resolver reproduced the same readiness
failure without reading user profiles or changing production files.

`fakeBin` now scopes an empty shell-PATH resolver to its test and restores the
previous function during cleanup. These absolute shell scripts need no shim
discovery. Production discovery, environment merging, startup deadlines and
manager behavior are unchanged; dedicated discovery/environment tests remain.
Manager checks passed three race-enabled repetitions with the slow default
resolver still injected, and the entire Codex package passed three
race-enabled repetitions. The full Go suite, including host E2Es, and
repository lint passed afterward with live opt-ins disabled. No production Go
code, provider implementation/configuration or dependency changed.

### Sidecar deadline-parity guard after registry consolidation

The full Playwright run found that the deadline-parity guard still scanned
`dispatcher.go` for the former name-to-class map. It parsed zero entries after
classification moved into the host-owned registration records. The guard now
reads `methods.go` and compares the complete parsed name set with the wire
documentation before checking sidecar read/deadline classification. Its
existing `interruptAgent` exception and all production policies are retained.
The complete-set assertion prevents a partial source scan from silently
reducing coverage. This source/declaration check complements the Go
registration/metadata checks.

All 23 sidecar transport checks passed. The complete `make test` and
`make lint` gates then passed with live opt-ins disabled: Go tests and host
build, TypeScript, 73 desktop unit tests, two build-helper tests, Electron
compilation and Playwright (734 passed, 7 skipped). Documentation was reviewed
separately and `git diff --check` passed. Production deadline selection,
dispatch classes, wire/persistence formats and dependencies are unchanged.

### Browser picker page-execution boundary

The element-picker DOM callback now lives in `electron/browserPicker.ts`.
`BrowserManager.pickPage` retains page lookup, active-pick ownership, the
unique cancellation event, annotation work and `finally` cleanup. It sends
the standalone callback to the selected Playwright page with the existing
event-name argument. The new module imports only the shared result type;
it adds no runtime module dependency or preload capability.

Native Electron smoke checks were expanded before extraction to characterize
immediate cancellation, Escape and selected text/label fields. They passed
before and after the move alongside existing selection/click-suppression,
annotation editing, session isolation, navigation, transfer and dialog checks.
A temporary TypeScript AST migration verified the identical callback body and
unchanged host tokens apart from its import/callback reference. A post-format
check also verified an identical emitted JavaScript callback AST and no runtime
imports in the extracted module. Selector generation, text bounds, listener
removal and Paladin's existing palette are preserved.

The complete `make test` and `make lint` gates passed with production source
fixed during final verification: Go tests and sidecar build, TypeScript,
73 desktop units, two build-helper tests, Electron compilation and Playwright
(734 passed, 7 skipped). Live opt-ins were disabled and native browser smoke
used an isolated profile with loopback fixtures. The existing release file
glob includes the compiled module. Documentation was reviewed separately and
`git diff --check` passed. Queue completion, picker cancellation/setup waits
and teardown policies retain their existing owners; wider lifecycle review
remains open. No provider implementation/configuration, dependency, wire shape
or persisted format changed. The broader goal remains active.

### Voice utility-process event boundary

Voice worker messages were trusted as `VoiceEvent` after only an object check.
Two new controlled-worker regressions first failed: malformed ready/error
notifications could settle a pending model load, and invalid field values
reached subscribers or ended an active take. Incoming messages are now
`unknown`; the current-child/timeout checks precede `isVoiceEvent` in
`voiceEvents.ts`, and lifecycle handling receives only the existing typed
five-event contract. The validator is independent of worker/timer ownership.

Valid packets retain optional/undefined fields, empty strings, zero, false,
extension data and object identity. Optional field types match the shared
contract; no event-specific required fields or new ranges were introduced.
Worker output remains unchanged. Existing error-message fallbacks, load/idle
deadlines, warm reuse and retirement policies are preserved. The model catalog
fixture loads the real validator alongside the manager, retaining its existing
root-selection and metadata checks.

All 76 desktop unit tests, TypeScript, Electron compilation and repository
lint passed. Four focused Playwright voice checks passed, including the real
bundled WASM/preload flow with synthetic silence, stop/cancel, warm PID reuse
and worker disappearance after app quit. The native fixture used isolated
data and a loopback provider catalog. Documentation was reviewed separately
and `git diff --check` passed. The full Go/Playwright suites were not repeated
for this localized Electron change; their last combined run is recorded above.
Microphone capture, recognition accuracy, same-worker stream correlation and
exit joining remain outside this checkpoint's evidence. No provider
implementation/configuration, dependency, worker wire shape, public API or
persisted format changed. The broader goal remains active.

### Agent browser reply ownership across connection changes

Host-event delivery now lives in `electron/hostEventDelivery.ts`, with explicit
dependencies for the current host, connection policy, browser execution,
renderer forwarding and reply errors. A deferred-result regression first failed
against the inline main handler: it looked up the global host on settlement and
sent the old request's image/file result to a replacement connection. Delivery
now captures the originating Sidecar instance before dispatch; later requests
still resolve the new current host. Retired-host errors retain the existing
diagnostic and are not retried against another host.

Eight controlled-host tests run the actual main initializer and delivery module.
They cover replacement ordering, method receivers, malformed required fields,
copy/stamp behavior, remote refusals, private-network overrides and original
error handling. The native streaming fixture now requests both a file read and
browser tabs, verifies the browser result at the loopback model, and checks that
internal requests bypass renderer delivery. Its initial runs identified fixture
omissions (the required tool reason and the former single-row assertion), which
were corrected without changing production behavior.

All 84 desktop unit tests, TypeScript, Electron compilation and repository lint
passed. The 16 focused Playwright checks passed across the native streaming/IPC,
browser-pane and URL-policy specs, with the corrected streaming spec rerun after
its fixture changes. Native browser smoke passed with live opt-ins disabled.
Documentation was reviewed separately and `git diff --check` passed. The full Go
and Playwright suites were not repeated for this localized Electron change.
No provider implementation/configuration, dependency, public API, wire shape,
persisted format or browser queue/teardown policy changed. Same-Sidecar child
generation correlation remains audit work; the broader goal remains active.

### Browser reply ownership across Sidecar child restarts

A real-child regression exposed the remaining restart case after connection
replacement was fixed: capturing a Sidecar still allowed its regular `invoke`
to send an old browser result to a restarted child. The fixture held a result,
crashed the first Node host, waited for the replacement ping and reused the
browser request ID. Before the fix, the new child received both fresh and
retired image/file payloads.

`Sidecar.bindCurrentProcess` now returns an invoker tied to the captured child
object. Main supplies that capability when a browser request starts. If the
child changes, it rejects before allocating transport state or writing; the
existing browser-reply diagnostic handles the rejection without retrying.
Current-child calls delegate to the existing `invoke`, preserving params,
results, host errors, per-method deadlines and availability/backpressure rules.
Regular fresh calls still resolve the current child. No worker, timer, queue or
subscription is added. Late stdout delivery remains separate audit work.

All 25 sidecar checks passed, including the previously failing real-child
restart flow and bound-invoker checks across pre-start, live, stopped and
explicitly restarted states. Both native Electron streaming/browser and
window-recreation flows passed. All 84 desktop unit tests, TypeScript, Electron
compilation and repository lint passed. Documentation was reviewed separately
and `git diff --check` passed. The full Go and Playwright suites were not
repeated for this localized transport change. No provider implementation or
configuration, dependency, external API, wire shape, persisted format or browser
execution policy changed. The broader goal remains active.

### Sidecar stdout source ownership

Two controlled regressions first failed against the unguarded stdout path.
After a real child restart, replaying a delayed callback on its retained stream
could settle the replacement's pending RPC and publish retired browser/lifecycle
events. A second fixture replaced the child inside an event callback; subsequent
lines from that same chunk were still delivered.

Chunk admission, decoded-line dispatch and overflow handling now check the
captured child object against the current owner. The latter two checks cover
replacement during synchronous delivery of an already admitted chunk. Retired
output cannot publish events, settle calls or trigger framing diagnostics/kills.
Current-child decoding, byte bounds, error text, callback error propagation and
restart/stop timing retain their existing paths. A stopping child can still
deliver while it remains current. No worker, queue or subscription is added.

The tests keep a real Node fixture's stdout and explicitly replay data after
restart, avoiding OS scheduling assumptions. They verify that the new pending
call waits for its own response and that current-child event delivery remains
usable. Reentrant replacement owns and joins both fixture stops. These checks
do not establish inherited-pipe disposal or descendant cleanup.

With production sources fixed, the complete Playwright suite passed: 738 tests,
seven opt-in skips and no retries reported. This includes all 27 sidecar checks
and the native streaming/browser, window-recreation and bundled voice flows.
All 84 desktop unit tests, two build-helper tests, TypeScript, Electron
compilation and repository lint passed. Live opt-ins were disabled. Documentation
was reviewed separately and `git diff --check` passed. The Go suite was not
repeated; no Go source changed. No provider implementation/configuration,
dependency, external API, wire shape or persisted format changed. The broader
goal remains active.

### Language-server failure ownership after replacement

`markBroken` previously accepted only a server kind/project key. A late failure
from an old warm-up could therefore remove a healthy replacement and install
the old failure's cooldown. A local fixture regression first reproduced that
replacement loss; additional failing cases covered an absent entry, overwriting
a prior cooldown and recording failure after manager closure.

Readiness callers now pass the server object they acquired. Under the existing
manager mutex, failure handling verifies that this object still owns the key
before changing the failure cache, registering cleanup or removing the server.
Current-owner failure retains its error text, one-minute cooldown, asynchronous
stop and tracked shutdown completion. Initialization, diagnosis, cancellation
classification and process shutdown deadlines retain their existing paths.
No additional worker, interface, registry or persisted state was introduced.

The regression starts and retires one real fixture process, initializes a
replacement, delivers the old failure and verifies the replacement still reports
the document's diagnostic. The complete LSP package passed three race-enabled
repetitions, including current-owner removal/Close and concurrent warm-up tests.

The complete Go suite, sidecar build and repository lint passed afterward.
A fresh IDE E2E used the rebuilt host, isolated data and a local fixture language
server to verify unsaved-buffer diagnostics, file editing and terminal RPCs.
Live-provider opt-ins were disabled for the Go suite. Documentation was reviewed
separately and `git diff --check` passed. The full desktop suite was not repeated
for this Go-only change. No provider implementation/configuration, dependency,
public API, wire shape, persisted format or UI changed. Connection/reaper joins
and readiness cancellation classification remain separate audit work; the
broader goal remains active.

### Language-server readiness context cleanup and failure classification

Diagnosis inspected `rctx.Err()` after calling its cancel function, so every
failed readiness wait looked interrupted, including a server initialization
error. The strengthened local-server regression first failed because the failed
process remained registered instead of entering the existing cooldown path.

The code now captures the wait context's error before releasing it. Actual
server failure reaches owner-checked removal, tracked asynchronous cleanup and
the existing one-minute cooldown. The first failed wait retains its `Timedout`
result; subsequent calls use the existing `Unavailable` cooldown result. Caller
cancellation and parent/readiness deadlines still preserve the pending server
and allow reuse. No deadline, wait lifetime, worker or public signature changed.

Three deterministic virtual-time cases cover those interrupted waits without
sleeping for the real deadlines. The process fixture verifies removal from
active status and immediate cooldown lookup after a real initialization error.

The complete LSP package passed three race-enabled repetitions. After a
test-only lint correction, the focused readiness cases passed three more
race-enabled runs. Host IDE RPC/stdio checks, the sidecar build and a fresh IDE
E2E passed; the E2E used the rebuilt host, isolated data and a local language
server for diagnostics, file editing and terminal operations. Repository lint
and `git diff --check` passed. The full Go and desktop suites were not repeated
for this localized context-lifetime fix. No provider implementation/configuration,
dependency, public signature, wire schema, persisted format or UI changed.
Broader connection/reaper ownership remains audit work; the goal remains active.

### Language-server diagnostic report cohesion

`internal/lsp/diagnostics.go` now owns the pure projection from published LSP
diagnostics to the existing report. It contains severity filtering, total error
counting, the first-20 selection, Unicode message bounds, source/code formatting
and stable location sorting. The manager retains selection, acquisition, waits,
failure classification and diagnosis; successful values go to the formatter.
No interface, service layer, worker or I/O was introduced.

Before production edits, five characterization cases passed through the manager
and local fixture server, including under the race detector. Those checks were
committed separately as `ad7f6b6`. They pin nil report slices, non-error filtering,
default severity, stable ties, one-based coordinates, existing unusual code/source
values, 300-rune truncation and selecting 20 errors before sorting while counting
all errors. After extraction, the cases run as direct unit checks and verify
unchanged serialized inputs. A custom-server identity check and a real-transport
manager check retain parameter and wiring coverage.

A one-time comparison verified the identical moved projection after the explicit
server-ID parameter substitution, unchanged acquisition/failure prefix, unchanged
code decoder and unchanged numeric bounds. The complete LSP package passed three
race-enabled repetitions; host IDE RPC/stdio checks, sidecar build, a fresh IDE
E2E and repository lint passed. The E2E used the rebuilt host, isolated data and
a local language server for diagnostics, file editing and terminal operations.
Documentation was reviewed separately and `git diff --check` passed. The full Go
and desktop suites were not repeated for this localized extraction. No provider
implementation/configuration, dependency, API, wire shape, persisted format or
UI changed. Lifecycle audit work remains open and the broader goal is active.

### Language-server initializer completion during shutdown

Process exit closes the LSP connection and releases initialization's pending
RPC, but previously stop could return before that goroutine cancelled its
context, recorded its result and published `ready`. A controlled regression
held initialization completion after process exit; all three concurrent Close
callers returned too early for active, broken-removed and idle-removed servers.

Server stop now joins the existing `ready` completion channel after observing
process exit. The manager's existing registered-stop accounting therefore also
covers initialization. No worker, state channel, timeout or cancellation policy
was added. Shutdown requests, exit notification and kill grace periods retain
their existing paths. Synthetic fixtures now explicitly publish initialization
completion when they model only pending process cleanup.

A local process fixture leaves initialization unanswered while still accepting
shutdown. Its regression waits for the initialization call to register, closes
the manager, then checks completed initialization and an empty pending map.
The virtual-time cases independently verify held completion across all three
removal paths, and existing cancellation tests retain reusable pending servers.
Connection reader/write helpers and the reaper remain separate audit work.

The complete Go suite passed with live-provider opt-ins disabled. The full LSP
package passed three race-enabled repetitions, and repository lint, sidecar
build and a fresh IDE E2E passed. The E2E used the rebuilt host, isolated data
and a local language server for diagnostics, file editing and terminal use.
Documentation was reviewed separately and `git diff --check` passed. The full
desktop suite was not repeated for this Go-only change. No provider
implementation/configuration, dependency, public signature, wire shape,
persisted format or UI changed. The broader goal remains active.

### Language-server write admission and caller cancellation

An LSP call previously waited on `writeMu` without observing its context.
Regressions first showed already cancelled/expired calls writing a frame and a
cancelled queued call remaining behind a held writer. The constructor now
initializes a one-slot admission channel. RPC sends observe caller cancellation
and connection closure while queued; after acquiring the slot they recheck
closure and cancellation before admitting a frame. The call's existing defer
removes its pending entry on every return.

Notifications and server replies retain their context-independent sends. An
admitted write still uses the existing completion timeout and stall retirement;
caller cancellation does not abandon a partial frame. A virtual-time case passed
against the original implementation before production edits and still checks
that policy. The pipe regression verifies only the held frame and a subsequent
valid RPC reach the peer, with no connection retirement from queued cancellation.
Other checks pin pending cleanup, expired contexts and encoding/closed-error
precedence. Fixture workers are joined after their pipes close.

The write gate adds no worker or timeout and is never closed; connection closure
uses the existing separate signal. JSON-RPC framing, active-write errors and
bounds remain unchanged. Underlying write-helper joins and other lifecycle
paths remain audit work.

The complete Go suite passed with live-provider opt-ins disabled. All LSP tests
passed three race-enabled repetitions. Repository lint, the sidecar build and
a fresh IDE E2E passed; the E2E used the rebuilt host, isolated data and a local
language server for diagnostics, file editing and terminal operations.
Documentation was reviewed separately and `git diff --check` passed. The full
desktop suite was not repeated for this Go-only change. No provider
implementation/configuration, dependency, public signature, wire shape,
persisted format or UI changed. The broader goal remains active.

### Electron core connection ownership

Main previously held mutable connection and Sidecar globals, and each switch
independently probed a candidate, saved settings and stopped the current host.
A controlled regression first held old-host retirement and showed two overlapping
switches creating candidates before the first handoff finished. Both could stop
the same original host and leave a superseded candidate running without an owner.
Baseline success and probe/write/rename failure checks passed before extraction.

The app now owns one `CoreHost` with explicit factory, file and notification
dependencies. It retains the active host, selected connection, candidate and
switch queue. Inputs are validated copies before queuing. The existing ping,
temporary-file mode/rename, old-host stop and publication order remain intact;
queued switches retire each previous selection before creating the next one.
Probe and persistence failures clean their candidates. Failed cleanup retains
ownership and must finish before another candidate can replace it.

Shutdown seals admission, stops the active and probing hosts and joins the queue.
Reentrant close callers share one completion published before stop callbacks run.
An interrupted handoff cannot activate a stopped candidate. Additional tests first
exposed duplicate reentrant cleanup and overwriting a candidate after cleanup
rejection; both now pass. No worker or timer was added. Construction deliberately
leaves the initial Sidecar stopped until main starts it, preserving browser smoke
mode. Persistence still occurs before old-host retirement, including when quit
subsequently prevents activation; no rollback or new storage format was added.

All 96 desktop unit tests passed, including 12 CoreHost cases. Type checking,
Electron compilation, both packaging-helper tests, browser smoke and repository
lint passed. The native IPC check now drives two concurrent local switches through
the real preload, verifies that the superseded candidate PID exited, checks the
saved mode and `0600` permissions, pings the survivor and recreates the window.
It and native host-event delivery passed in the full desktop run.

The full Playwright run finished with 737 passed, seven skipped and one failed:
the existing prevented-wheel scroll-follow check measured a 34-pixel gap after
its initial bottom assertion. Five isolated repetitions produced four failures
and one pass. That check uses only the renderer and fake bridge; those sources,
its spec, Vite configuration and page entry match HEAD, and it does not load the
modified Electron host. This remains an outstanding renderer check, rather than
a claimed green full suite or an unrelated change in this milestone. No Go source
changed, so the full Go suite was not repeated after its successful preceding
checkpoint. Documentation was reviewed separately and `git diff --check` passed.
No provider implementation/configuration, dependency, renderer capability,
public protocol or persisted format changed. The broader goal remains active.

### Language-server transport worker completion

Process exit previously released pending LSP calls without joining the transport
reader or a write helper left behind by a stalled send. Six controlled regressions
held one worker after simulated process exit and completed initialization. Three
concurrent Close callers returned early for every active, broken and idle case.

Each connection now registers its reader before launch and write helpers under
the same mutex that seals write admission. Server stop joins those workers after
process exit closes the pipes and initialization completes. Connection close
itself remains a signal, avoiding a self-join from the reader. The separate wait
requires owner-closed I/O and returning callbacks; production callbacks remain
the server's own diagnostic/configuration handlers. No worker or timeout was
added, and stalled sends retain their existing bounded return without waiting
for the helper. Framing, cancellation admission, response handling, shutdown
requests, exit notification and kill grace periods remain unchanged.

The new held-worker cases and adjacent shutdown/cancellation regressions pass.
The complete Go suite passed with live-provider opt-ins disabled, and the full
LSP package passed three race-enabled repetitions. Repository lint, the sidecar
build and a fresh IDE E2E passed. The E2E used the rebuilt host, isolated data
and a local language server for diagnostics, editing and terminal operations.
Documentation was reviewed separately and `git diff --check` passed. The full
desktop suite was not repeated for this Go-only change; its preceding
scroll-follow failure remains recorded above. No provider implementation or
configuration, dependency, public signature, wire shape, persisted format or
UI changed. The reaper and other resource lifetimes remain separate audit work,
and the broader goal stays active.

### Language-server replacement cleanup ownership

The manager previously overwrote an exited server when a new instance started
successfully. Process exit can precede initialization and transport completion,
so that old cleanup escaped the stop group and Close could return too early.
A regression first reproduced this with held old initialization, a real local
replacement serving diagnostics and three concurrent Close callers.

Successful replacement now registers the old instance under the manager mutex
before overwriting its project key, then uses the existing asynchronous stop
helper. The replacement remains usable while old cleanup finishes. Failed
spawns and cooldown returns retain their old map entry; characterizations pin
that ownership, existing errors and failed-server status. No interface, timeout,
diagnostic projection, persisted format or provider configuration changed.

The new regression and adjacent ownership checks pass. The complete Go suite
passed with live-provider opt-ins disabled, and the full LSP package passed
three race-enabled repetitions. Repository lint, the sidecar build and a fresh
IDE E2E passed; the E2E used isolated data, the rebuilt host and a local language
server for diagnostics, editing and terminal operations. Documentation was
reviewed separately and `git diff --check` passed. The full desktop suite was
not repeated for this Go-only change; its earlier scroll-follow failure remains
recorded above. The reaper and broader resource audit remain open, and the
overall goal stays active.

### Language-server reaper completion

Manager Close previously signalled the idle reaper but did not join its return
or deferred ticker cleanup. With completion reporting present but Close
unchanged, immediate, idle and post-tick cases first failed. The in-progress
reaper-cleanup case already passed, characterizing the existing registered-stop
wait, cancellation/sealing order and exact one-minute polling cadence.

Construction now initializes one completion channel before the existing worker
launches. The worker publishes completion after its ticker stops. Close retains
its cancellation, admission sealing, stop and warm-up waits, then joins that
signal. Repeated and concurrent callers share it. No worker, timer, interval,
interface, protocol, persisted format, provider configuration or UI changed.

The focused reaper and adjacent shutdown regressions pass. The complete Go suite
passed with live-provider opt-ins disabled, and the full LSP package passed three
race-enabled repetitions. Repository lint, the sidecar build and a fresh IDE E2E
passed; the E2E used isolated data, the rebuilt host and a local language server
for diagnostics, editing and terminal operations. Documentation was reviewed
separately and `git diff --check` passed. The full desktop suite was not repeated
for this Go-only change; its earlier scroll-follow failure remains recorded
above. The broader resource audit and overall goal remain active.

### Session-index refresh admission and shutdown contract

The index's refresh mutex ignored cancellation while queued. Two regressions
first stayed blocked behind held refresh admission after cancellation/deadline;
two more returned a source filesystem error for an already interrupted caller.
The no-op-source and closed-index characterizations passed before production
edits. A runtime characterization also confirmed fresh FTS recall remains usable
after turn shutdown. Closing the database in `ShutdownTurns` would violate that
contract while the host is still draining admitted RPCs, so its disposal boundary
is preserved for separate review.

Valid refreshes now share a context-aware admission channel, initialized once
without the database mutex. A selected caller rechecks cancellation before
filesystem access and releases its slot on every return. Tests verify that an
interrupted caller also returns while the database mutex is held, leaves indexed
rows unchanged and allows the next refresh to remove stale rows. No-op sources
still succeed and a zero-value closed index retains its existing background-call
error. Normal scans, transactions, ranking, schema, fallback and persisted data
are unchanged; active filesystem operations retain their existing interruption
limits. No worker, timer or dependency was added. Recall fixtures now explicitly
stop their runtimes and close the pool after searches finish.

All index and focused runtime recall checks pass. The full index suite and
runtime recall cases passed three race-enabled repetitions. The real-stdio
recall E2E passed with a newly built host, isolated data and a local model fixture,
including cache repair, indexed results and successful host shutdown. The complete
Go suite passed with live-provider opt-ins disabled, and repository lint passed.
Documentation was reviewed separately and `git diff --check` passed. The full
desktop suite was not repeated for this Go-only change; its earlier scroll-follow
failure remains recorded above. Full resource disposal and the broader goal
remain active work.

### Transcript follow intent and cancelled input

The recorded scroll-follow failure reproduced against the current renderer:
all three initial attempts failed, with two failures remaining after retries and
one retry pass. The transcript's wheel/touch listener unpinned before a later
listener could cancel the event. Three additional E2Es then failed on both
attempts: synthetic wheel and touch events cancelled by an ancestor, and a real
wheel input cancelled by a later ancestor listener. Subsequent streamed output
stayed hundreds of pixels below the viewport, confirming a persistent follow
error rather than only a transient geometry assertion.

One page-owned `TranscriptFollow` now holds pinned state and pending input
intent outside the DOM renderer. Pending intent guards already queued pins
immediately, while one coalesced frame commits only uncancelled input after
dispatch. Reading the final cancellation state keeps prevented gestures from
disabling follow. Explicit pin/unpin supersedes pending events, including
session/history navigation and deliberate inspection. The view retains its
geometry, nested-scroll policy, resize observer and paint scheduling. The
controller receives its frame and notification dependencies and starts no work
during construction. Palette, styling, controls, IPC and persisted data do not
change.

Eight unit cases cover queued pins, late cancellation, coalesced mixed inputs,
explicit overrides and readers who already scrolled away; all 104 desktop unit
tests and type checking pass. All 14 scroll-follow E2Es passed, including the
unchanged original prevented-wheel test, all three new regressions and existing
scroll/resize/fold behavior. The full desktop Playwright suite then passed with
741 passed and seven skipped, with no failed or flaky results. This resolves the
earlier scroll-follow failure recorded above. Native streaming, window recreation,
voice and website bounds checks passed in that run. Renderer/Electron builds,
both packaging-helper tests and repository lint passed. The host was rebuilt for
native checks; the full Go suite was not repeated because no Go source changed.
Documentation was reviewed separately and `git diff --check` passed. The overall
refactoring goal remains active, including the separate runtime-disposal review.

### Checked MCP parameter encoding

The outgoing parameter helper discarded JSON encoding errors. Ten regressions
first observed requests/notifications reaching the transport with their entire
`params` omitted for unsupported values, malformed raw JSON and a failing custom
marshaler. A public `CallTool` regression also observed a malformed argument
reach a real local HTTP server and return a success response. Nine valid-value
wire characterizations passed before production edits.

Requests and notifications now share one checked message encoder. Encoding
failure returns before send with method context and a wrapped cause, leaving
pending-call cleanup and client lifetime intact. Tests verify a following ping,
existing request-ID allocation and retired-client error precedence. Valid nil,
typed nil/null, empty object/array, false/zero/empty text and raw object frames
remain byte-for-byte identical. The HTTP test now rejects invalid arguments
locally and completes a subsequent valid call. No new worker, timer, dependency,
public signature, configuration or persisted format was added.

The watcher review also retained its existing callback boundary: a failure status
callback can synchronously close the manager, so joining the entire watcher would
self-deadlock. Its current-client, stale-generation and callback-close checks
passed unchanged. Broader watcher resource accounting remains separate from
notification completion.

All focused encoding checks, the full Go suite (live-provider opt-ins disabled),
three race-enabled MCP repetitions and repository lint passed. A real-stdio E2E
built the current host and used local model/MCP fixtures to verify tool use, tool-list refresh, restart,
reconfiguration, removal and successful shutdown. Documentation was reviewed
separately and `git diff --check` passed. The full desktop suite was not repeated
for this Go-only change; its preceding green checkpoint remains recorded above.
The overall goal remains active.

### Voice stream cleanup after a failed final flush

The worker detached its active stream before calling the binding's synchronous
`stop()`, which can fail during the native stop or forced transcription pass.
That error skipped `close()`, leaving the detached stream without an explicit
cleanup attempt. Two regressions first failed because the close call was absent,
including a case where closing would itself fail. Three characterizations of
successful stop, close-only failure and existing cleanup behavior passed before
the production change.

The existing best-effort stream closer now accepts the detached stream. Stop
uses it only when the flush throws, then forwards the original error. A secondary
close failure uses the existing worker diagnostic without replacing the flush
error. Successful stop/close/completion ordering, final-line events, close-only
errors, line-index reset, warm-model reuse and cancel/replacement/shutdown behavior
remain unchanged. No stream ID, event shape, timer, dependency or UI change was
introduced. The bundled binding dispatches its callbacks synchronously; these
tests do not invent asynchronous callbacks or claim broader event correlation.

Five tests execute the actual worker source in an isolated Node thread with a
controlled transcriber and Electron parent-port shim. The fixture joins that
thread before deleting its temporary files. All 109 desktop unit tests, type
checking, renderer/Electron builds, both packaging-helper tests and repository
lint passed. All four voice E2Es passed, including the native Electron test using
the bundled WASM and synthetic silence through preload/main IPC. That test checks
stop/cancel, warm PID reuse and worker exit after app quit; it does not record a
microphone or assess speech accuracy. The local model checksums were verified
and worker assets refreshed with network fetch disabled.

Documentation was reviewed separately and `git diff --check` passed. The full Go
and full desktop suites were not repeated for this worker-only change; their
preceding checkpoints remain recorded above. OpenCode Go and OpenRouter were
not changed or accessed. The broader resource audit and overall goal remain active.

### Interactive terminal output ownership

Terminal startup mixed validation, capacity reservation, PTY launch and hub
publication with an inline output/reaping worker. `terminal.go` now delegates
that last lifecycle to `terminal_output.go`, alongside the existing focused
`terminal_input.go`. The reader receives the published terminal entry explicitly
and continues to use the hub's direct event sink. A read-only comparison confirms
that its body matches the preceding implementation after substituting the
entry's fields for the captured command, PTY and session ID.

Two real-PTY characterizations passed before and after the extraction. They cover
natural exit codes 0 and 7 with NUL and non-UTF-8 bytes, complete base64 output
before exit, process reaping and hub removal before the exit event. As this is a
behavior-preserving extraction, these tests pin existing behavior rather than
asserting a new behavior that should fail against the baseline. Existing input,
capacity, startup/close races, group cleanup and blocked-output cases also pass.
No extra worker, cancellation path, join, buffer limit, shell choice or wire
format was added. Direct output backpressure and best-effort unjoined close
remain the existing policy.

Three race-enabled repetitions of the focused terminal lifecycle/input checks
passed. The rebuilt Go host passed the real-sidecar IDE E2E, including an
interactive terminal; real-stdio terminal and EOF/SIGTERM ownership checks also
passed. The complete Go suite passed, rerunning the changed host package and
reusing valid cached results for unchanged packages. Repository lint passed.
The core README now maps the terminal modules
and corrects its stale shell-job wait-action reference to match the existing
status/cancel and automatic-completion behavior.

The runtime storage review also traced the unresolved final-disposal boundary:
both turn shutdown and the host RPC drain can return before all users finish.
Closing the index there would need stronger quiescence evidence or a change to
the established grace-period behavior. Its lifetime is retained and the open
audit is documented. OpenCode Go and OpenRouter remain untouched. The overall
goal remains active.

Documentation was reviewed separately and `git diff --check` passed. The full
desktop suite was not repeated for this Go-only extraction; the targeted
real-sidecar flow and preceding full-suite checkpoint are recorded above.

### Sidecar readiness during stop

A restarted host is announced to the client only after it answers a readiness
ping. `Sidecar.stop` keeps the child current while it ends stdin and drains
final replies, and the readiness loop, success path and "announcing anyway"
fallback checked only child identity. A fixture host that held the replacement's
ping and answered it (successfully or with an error) after stdin closed
reproduced both paths: `onRestart` fired while shutdown was in progress.

Those three checks now go through one predicate that also requires the sidecar
not to be stopping. Stdout processing during shutdown, grace periods, ping
deadlines, restart backoff and request settlement are unchanged, and a normal
restart is still announced once its ping is answered. The regressions use the
real `Sidecar` class and a local Node child that signals each step with an
event, so no sleeps decide the ordering. The sidecar and native host-streaming
specs, 109 desktop unit tests, typecheck and lint passed. No Go, provider,
dependency, wire or persisted-format change was made.

### Claude catalog refresh ownership

`staleCache` started its background refresh with a bare `go`. The refresh
launches a Claude CLI under the runtime's side context, but shutdown joined only
the scheduled warm-ups, so a refresh could still be running (or start) after
`ShutdownTurns` returned. Two regressions reproduced this: shutdown returned
while a held refresh was running, and a stale read after shutdown still started a
load.

The cache now takes an optional `background` runner that reports admission; the
Claude catalog supplies the existing `claudeWarmups` owner, so refreshes are
cancelled by the side context and joined by the same close. A refusal leaves the
stale value being served and the refresh flag clear. A nil runner keeps the plain
goroutine for caches with nothing to join. TTLs, first-load serialization,
failure handling and loader deadlines are unchanged. The complete Go suite, three
race-enabled repetitions of the affected tests and repository lint (including
`deadcode`) passed. The desktop suite was not repeated for this Go-only change.

### Orphaned provider keys are reported

Adding a provider stores its key first, then writes the catalog. When the
catalog write fails, the key is removed so no orphan remains; that removal's
error was discarded, so a locked or failing keychain left a credential behind
with no trace. A regression (read-only config directory plus a key store whose
`Delete` fails) reproduced the silence.

The failed removal is now recorded in the global error log
(`<data>/logs/errors.log`, key values masked by the existing redactor) under
`providers:orphaned-key`. The caller still receives the catalog write error, which
is the failure it can act on; the cleanup error never replaces it. No key store
interface, catalog format, or success path changed.

Review of the other production error discards found them already explained at
the site (best-effort caches and derived files, rollback cleanup after the
primary error is returned, optional metadata write-backs) or compatible
loose-decoding fallbacks. The only production `panic` is the static item
registration check in `internal/custom`, a programmer-error invariant. The two
`context.Background()` calls inside functions that receive a context are
deliberate (the Claude client's process lifetime outlives its start context; a
nil-context guard in the permission gate). Those are accepted, not changed.

### Releasing the session-search index at host shutdown

The runtime acquired the full-text index at construction and nothing ever
released it; `ShutdownTurns` could not, because the host drains admitted
requests after it and a closed pool would turn their searches into scan
fallbacks. `dispatcher.close` now returns whether every admitted request finished
within its grace, and the EOF path calls the new `ReleaseSessionIndex` only when
it did, recording a close error in the global log. A timed-out drain leaves the
index to process exit. Grace periods, ordering and notice flushing are unchanged.

New tests cover the drain report (idle, busy, repeated close) and release
idempotence with the scan fallback afterwards. The complete Go suite, lint and
`deadcode`, and race runs of the host shutdown, dispatcher and search tests
passed. The desktop suite was not repeated for this Go-only change; the signal
path still relies on process exit. This choice was left to the maintainer's
judgment after the alternatives (leave to exit, or a new grace wait) were
described.

### Local dependency and secret hygiene

No vulnerability or secret scanner is installed here, and installing one from a
public source is outside the rules. A one-off `git grep` of tracked files and of
the lines added since the refactor baseline found credential-shaped strings only
in three redaction-test fixtures (truncated, obviously fake values); the added
lines had none. That check is now repeatable as `make hygiene`, which `make check`
runs between lint and test: `go mod verify` against the local module cache, and
`desktop-app/scripts/secret-scan.mjs`, an offline pattern scan of tracked files
that prints file, line and kind but never the value. The fixtures are allowlisted
by path. Unit tests cover reporting without echoing the value, private key blocks,
non-matches and the allowlist.

Limits: this is a pattern check over the working tree, not a history scan, an
entropy detector or a vulnerability audit (`go.sum` and the pnpm lockfile are
skipped; their integrity is the package managers' job), so a dedicated approved
scanner remains the better tool when one is available. `go.mod`, `go.sum` and
`pnpm-lock.yaml` have no changes in the refactor range, and `go mod verify`
passed. ESLint, knip, Prettier, typecheck and the 113 desktop unit tests passed.

### Strict optional properties

The goal names stricter TypeScript flags that the configuration lacked. Trial
compiles measured both: `exactOptionalPropertyTypes` produced 22 errors across
10 files and `noUncheckedIndexedAccess` about 208 (197 renderer, 11 Electron).
The first is now enabled in `tsconfig.json`, which the Electron and e2e
configurations extend.

Every error was a property that really can hold `undefined` at run time (JSON
drops it on the wire, or the caller passes an optional value through), so the
declarations now say `| undefined` instead of the code changing: the browser
state URL, egress options, voice model description, submit/suggest request
fields, subagent error, custom-item `enabled`, MCP `shadowed`, the browser tab's
page list and control owner, and a few local shapes. The one runtime-touching edit
is the session-cookie write, which now omits `secure`/`httpOnly` when the browser
did not report them rather than passing `undefined` to Electron; a new test pins
that. There are no `any` annotations in `src`, `electron` or `contracts`.

The complete desktop suite (744 passed, 7 skipped), 113 unit tests, all three
type checks, ESLint, knip and Prettier passed. `noUncheckedIndexedAccess` is enabled
for the Electron main-process config only (see below); the renderer's ~197 sites
remain: each of its sites is an index read whose fix is either a guard that
could change behavior or a non-null assertion that weakens the flag, so it needs a
per-module pass with its own characterizations. The repository also has no
architecture decision records; adding them is documentation work still open.

### Checked indexed access in the Electron main process

`tsconfig.electron.json` now sets `noUncheckedIndexedAccess`, so every
`array[i]` and regex group read in `electron/` is typed as possibly undefined.
Its 11 sites needed small guards, each keeping results identical for every input
the code can receive: the annotation colour falls back to removing the custom
property (`?? null`) instead of passing `undefined`; the egress proxy's `pinned`
lookup guards an empty address list (decisions are only made for a nonempty one)
and `forwardable` reads header name/value pairs without assuming an even length;
`connectTarget` destructures its two regex groups; and the browser smoke fails
with a clear message if no initial tab exists. The renderer and e2e configs are
unchanged, so Electron files are checked strictly only when built for Electron.

The browser, egress, CDP bridge and cookie specs, the native browser smoke
(isolated sessions, frames, transfers, annotations and network policy), all type
checks, ESLint, knip and Prettier passed. About 197 renderer sites remain.

### Native-page cover and follow helpers leave the side pane

`sidePane.ts` (1,909 lines) held, beside tab management, two self-contained
pieces for keeping a native page correct: the per-frame loop that follows a
moving surface, and the DOM-only checks for what covers a page (open modals, the
IDE explorer, a hit-test grid, the toast) with the still image shown in its
place. They moved to `sidePane/followSurface.ts` (loop state, `followNative`,
`stopFollow`, `isFollowing`) and `sidePane/nativeCover.ts` (`modalCoveringPage`,
`overlayOver`, `showStill`, `clearStillSoon`). The logic is moved verbatim; the
pane still decides when to freeze, sync or hide a page because that depends on
its tab and mode state, which was left in place rather than exposed through a
wide interface. `sidePane.ts` is now 1,783 lines.

The web, native website-bounds (including a panel sliding under a real native
view), pane, browser-pane, drawer, IDE and main-IPC specs passed, then the full
suite (744 passed, 7 skipped), 113 unit tests, typecheck, ESLint, knip and
Prettier. The rest of the file (tabs, jobs, side chats, agent tabs, the paint
loop) still needs the same treatment.

### Running-commands tab leaves the side pane

The tab that lists commands the agent left running was built, painted and acted
on inside `sidePane.ts`. Its builder, painter and stop action now live in
`sidePane/jobsTab.ts`, following the other tab modules: the pane passes a key and
two callbacks (refresh, stop) and the job list to paint, and keeps what depends on
its own state: the job list, the toolbar badge and opening the tab. Stop still
toasts on success and failure and only refreshes after a successful stop.

Only opening the tab was covered, so `e2e/runningJobs.spec.ts` was added first:
the empty state, listing only this chat's commands with the auto marker and badge,
stopping one (toast, row removed, badge updated) and a failed stop (reason shown,
row kept). It passes unchanged on the code before and after the move. The full
suite (747 passed, 7 skipped), typecheck, ESLint, knip and Prettier passed.
`sidePane.ts` is now 1,750 lines.

### Saved side-chats menu leaves the side pane

The pane's history menu (load a conversation's saved side chats, draw them with a
relative age and message count, show the empty/error states, drop a deleted row)
sat in `sidePane.ts` beside the tab operations it triggers. Loading, drawing and
closing now live in `sidePane/savedChats.ts`, taking the menu's three elements;
`closeMenu` and `openMenu` remain one-line wrappers so no call site changed, and
reopening or deleting a chat stays in the pane because it edits the tab set. The
stale-answer guard (ignore a list that arrives after the chat changed or the menu
closed) moved with the code.

The existing specs covered list, reopen and delete, so `e2e/savedChats.spec.ts`
was added first for what they did not: titles, relative ages and counts
(including the untitled fallback and the existing "1 messages" wording, which is
kept), the error message, and the empty note after deleting the last chat. It
passed before and after the move. The full suite (750 passed, 7 skipped),
typecheck, ESLint, knip and Prettier passed. `sidePane.ts` is now 1,709 lines.

### Transcript paging leaves the sessions module

`sessions.ts` (1,363 lines) listed, opened, renamed and deleted sessions and also
owned how a long transcript is paged: seven pieces of module-level state
(window start, more-available flag, loading flag, the in-flight fetch, the paint
guard, the prefetched page, the queue of fetched turn groups) and the functions
that fetch, queue, prepend and jump through older turns. That block (about 270
lines) is now `sessions/earlierHistory.ts`, a factory `createEarlierHistory`
whose only outside dependency is the session-open counter, passed in as
`() => openGeneration` rather than shared as a global. It returns the five
operations the module needs (`loadHistory`, `renderHistory`, `loadEarlierIfNear`,
`jumpToStart`, `reset`); `sessions.ts` creates one and keeps `loadHistory` as its
export for the undo feature. The code moved with only that substitution, so
generation checks, the one-fetch-at-a-time rule and the Jump to start behavior are
unchanged.

The history-page and history-scroll specs (paging, prefetch, the near-top load,
Jump to start) already pinned this, and they and the switch-chat, undo and
session-list specs passed, then the full suite (750 passed, 7 skipped), 113 unit
tests, typecheck, ESLint, knip and Prettier. `sessions.ts` is now 1,094 lines.

### Concurrent shutdown is pinned

The signal handler and the EOF path can both call `ShutdownTurns`, so a SIGTERM
arriving during a normal host exit enters it from two goroutines. Nothing covered
that. `TestConcurrentShutdownTurnsAllReturnAndStopTheTurnOnce` runs three
simultaneous callers against an active turn under virtual time: every call
returns, the turn is stopped, and it finishes exactly once. It passed five times
with `-race` without any source change, so this is a recorded guarantee rather
than a fix. The signal path still exits the process directly after turn
shutdown and does not release the search index or flush queued notices; that
difference from the EOF path is documented in ADR 004 and left as is.

### Claude thread watchers are joined at shutdown

Each live Claude thread runs a `watch` goroutine that ends when its client
closes. `closeClaudeThreads` closed the clients but never waited for the watchers,
so one could still be publishing a session refresh or recording a task event after
`ShutdownTurns` returned. A `watched` channel now closes when `watch` returns, and
shutdown waits for it after closing the client. The wait is bounded (three seconds
per thread, all threads in parallel) with a stderr line if it expires, because an
unbounded join would let a status sink that cannot drain hold up process exit,
which is a new failure mode. The adoption helper is deliberately not joined: it
waits on a hub turn that turn shutdown has already finished and then closes an
already-closed client.

The regression runs a real fake-CLI thread and requires the channel to be closed
when `closeClaudeThreads` returns (it did not compile before the field existed); a
virtual-time test pins the bounded wait, including a nil channel for hand-built
threads. The Claude tests under `-race`, the real-stdio Claude shutdown tests, the
complete Go suite, lint and `deadcode` passed. The Codex adopted-thread watchers
have not had the same treatment.

### Codex thread watchers are joined at shutdown

The Codex counterpart of the Claude change: each live thread's `watch` goroutine
now has a `watched` channel, `codexThreadsClose` returns the threads it closed, and
`ShutdownTurns` waits for the watchers after closing the Codex clients, at most
three seconds in total. The wait comes after the client close because a watcher with
queued work only stops then; waiting inside `codexThreadsClose` would only have spent
the timeout. `awaitClosed` now looks at the channel before consulting the limit, so a
watcher that has already finished is never reported as running when a shared budget
runs out (covered in the virtual-time test).

A real fake-app-server thread is the regression. The Codex tests under `-race`, the
real-stdio Codex and shutdown tests, lint and `deadcode` passed, and the complete Go
suite passed run with packages in series (34 packages, exit 0).

While verifying, `go test ./...` with packages in parallel failed in `cmd/agent-host`,
in timing-sensitive real-process tests (`TestStdioTerminalOwnerClosesAtHostShutdown`,
`TestStdioShutdownCancelsClaudeAuthStatus`). The same failures reproduced on the
committed code without this change, 3 runs out of 3, while the machine's load average
was about 39 (a runaway container-network process plus security agents); the tests
passed alone and the whole package passed 3 of 3 runs on its own. They are load
sensitive, not caused by this change.

## Completion audit

A requirement-by-requirement check of the goal against the tree at the commit
that adds this section. "Met" means the requirement is satisfied across its scope
with the cited evidence; "Partly" names what is missing; nothing here is a
percentage. The goal is **not complete**.

| Requirement | Status | Evidence and gap |
| --- | --- | --- |
| Automatic formatting and linting | Met | `make fmt`, `make lint` (golangci-lint with errcheck/errorlint/staticcheck/gocritic, `deadcode`, ESLint type-aware, knip, Prettier) and `make check`; no style review needed. |
| Tests protect behavior, with a hierarchy | Met | Go unit and real-stdio tests, 113 desktop unit tests, 744 Playwright specs plus native Electron and browser-smoke checks; each defect fixed in this work has a regression that failed first. |
| Small modules, obvious boundaries | Partly | Go packages and the Electron main are split by responsibility. `desktop-app/src/features/sidePane.ts` (1,709 lines after three extractions) and `sessions.ts` (1,094 after paging moved out) still mix several concerns, and `runtime/hub.go`, `prompt.go` and `agent.go` exceed 900 lines. Not yet analysed from call paths. |
| Intentional error handling | Partly | One `panic` (a static-registration invariant); discards are commented or best-effort; the orphaned-key and encoding failures were fixed. About 325 `_ =` sites were triaged by sampling, not exhaustively. |
| Observability | Partly | Per-session and global error logs exist (`errlog`); no structured tracing or timing spans, and none was added. |
| Dependency discipline | Partly | `go.mod`/`go.sum`/lockfile unchanged in range, `go mod verify` passes, knip checks unused code. No vulnerability audit or automated update routine is available offline. |
| Secrets out of source control | Partly | `make hygiene` pattern scan passes; no history scan or entropy detector, and no scanner is installed. |
| Review focus, decisions documented | Met | `CONTRIBUTING.md`, PR template, `docs/adr/` (4 records), ownership/IPC inventories, this ledger. |
| Functions do one thing; explicit dependencies | Partly | Many owners were made explicit (registry, hub, caches, Sidecar). 57 package-level `var`s remain in Go that were not individually reviewed. |
| `context` conventions | Met in scope | The two `context.Background()` calls in context-taking functions are deliberate. Contexts stored in structs (runtime-owned `sideCtx`, manager contexts) are lifetime owners, not request contexts. |
| Goroutine and resource ownership | Partly | Shutdown joins exist for MCP, LSP, Codex/Claude discovery, warm-ups, cache refreshes, terminals and the search index. Claude and Codex thread watchers are now joined (bounded). Open: the adoption and interrupt helpers, inherited pipes, browser queues. |
| Strict TypeScript | Partly | `strict`, `exactOptionalPropertyTypes` everywhere, `noUncheckedIndexedAccess` in the Electron main only; no `any`. The renderer's ~197 indexed reads are an accepted gap (a blanket guard can change markdown parsing at out-of-range reads). |
| Electron trust boundaries | Met | Context isolation on, no Node integration, sandboxed views, narrow typed preload, caller identity checked per call; guest `nodeIntegrationInSubFrames` only loads the sandboxed preload. |
| IPC typed and validated | Partly | All 36 desktop channels are typed and checked; downstream Go decoding was audited for the IDE, session identifier, file path, workspace, memory, hook, customization, MCP-config and provider families (see IPC-BOUNDARIES). The turn, approval, subagent, side-chat, job, worktree, undo and catalog families remain unaudited. |
| Cross-process contracts versioned | Partly | Contracts are typed and documented, and the registry/PROTOCOL test keeps them in step; there is no explicit protocol version number. |
| Behavior preserved | Met in checked scope | Full Go suite, full Playwright run (744 passed, 7 skipped), native smoke and real-sidecar flows pass after every milestone; live-provider paths are opt-in and were not run. |

## Remaining audit and refactoring

The overall goal remains in progress. Each area needs caller analysis and
focused behavioral coverage before changing its implementation:

| Area | Work and evidence still needed |
| --- | --- |
| IPC | Maintain the per-channel [desktop inventory](IPC-BOUNDARIES.md) and continue downstream Go RPC decoding, guest/browser-preload messages, pushed events and shutdown ownership. Preserve valid requests and established errors; shared types alone are insufficient. |
| Go concurrency | Continue the [resource lifetime map](RESOURCE-LIFETIMES.md), including pending integration, background-work, process and shutdown paths. |
| Error handling | Review ignored errors, expected-failure panics and errors crossing boundaries; preserve observable error behavior. |
| Module cohesion | Identify mixed responsibilities from actual call paths, then extract concrete collaborators with small APIs. Avoid a broad rewrite or speculative interfaces. |
| State and lifecycle | Review shared mutable state and event subscriptions; make dependencies and disposal explicit without changing ordering or UI behavior. |
| Construction | Verify that constructors establish usable objects and that resource acquisition has a matching cleanup path. |
| Quality automation | Retain local gates and tests; assess repeatable local checks for architecture, dependency and secret hygiene. CI is outside the current roadmap. |
| Documentation | Keep build/run/test instructions and architectural decisions aligned with each verified change; add onboarding guidance for gaps. |

Do not mark this goal complete based solely on green tests or an individual
extraction. Completion requires evidence across the full scope above.
