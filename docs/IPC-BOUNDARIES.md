# Desktop IPC boundaries

The desktop exposes 36 request/reply channels and one audio send through the
context-isolated preload. Their signatures are declared in
[`desktopIpc.d.ts`](../desktop-app/contracts/desktopIpc.d.ts); renderer features
use the capabilities in [`api.ts`](../desktop-app/src/core/api.ts).
This inventory records existing runtime checks and delegation. It does not
change accepted inputs or failure behavior.

## Caller identity and ownership

[`createTrustedIpc`](../desktop-app/electron/trustedIpc.ts) checks both the
sender's `WebContents` and main-frame object against the current app window
for every call. URL equality is insufficient. Request/reply calls from other
frames are logged and rejected; foreign audio sends are silently ignored.
Registrations live for the app process and continue to work after macOS window
recreation. Type declarations describe inputs; they do not validate them.

[`main.ts`](../desktop-app/electron/main.ts) owns app/window orchestration and
registers the channels below. It supplies the trusted registrar to
[`registerBrowserIpc`](../desktop-app/electron/browserUiIpc.ts) for the ten
local-browser toolbar channels. That module owns their request IDs and uses
callbacks to read the current host and connection mode. Its browser service
contains only the methods these handlers use. The separate agent-browser
request queue and browser implementation retain execution and egress policy.

Main constructs one app-lifetime [`CoreHost`](../desktop-app/electron/coreHost.ts)
with explicit host factory, connection-file and change-notification dependencies.
It owns the selected connection, active Sidecar, probing candidate and switch
queue; IPC and browser callbacks read its current host when admitting work.
Switches validate and snapshot input before queuing. Each candidate retains the
12-second ping, temporary file with mode `0600`, rename and 10-second old-host
stop before activation and the existing restart event. Persistence still precedes
retirement; shutdown during retirement does not roll the saved selection back.

Only one switch may probe/persist/retire at a time. Probe or persistence failure
stops its candidate with the existing one-second grace, and a failed cleanup
must finish before another candidate replaces its ownership. App shutdown seals
admission, stops the active host with the existing eight-second grace, stops an
in-flight candidate and drains queued switches. Reentrant close callers share
one completion; stop failures are retained and reported before app exit. The
constructor does not start the initial Sidecar, preserving the browser-only
smoke path. No renderer capability, wire shape or connection format changes.

## Request/reply channels

No-input handlers ignore payload arguments. Keyed personal-view operations
act on views already created through the validated `views:ensure` path; they
do not create arbitrary views or interpret a name as a filesystem path.
Keep their existing no-target and hide behavior when refactoring.

| Channel | Runtime check and effect |
| --- | --- |
| `agent:invoke` | Requires a nonempty string method. Parameters go to the sidecar's bounded JSONL transport and method-specific Go decoding. |
| `core:connection` | No input; returns the selected connection. |
| `core:setConnection` | `validateConnection` accepts local mode or a restricted SSH target and absolute remote binary path without NUL/newlines. `CoreHost` serializes the candidate-host/persistence path and refuses switches during shutdown. |
| `app:metrics` | No input; aggregates Electron process metrics. |
| `app:takePendingOpen` | No input; consumes the pending notification session once. |
| `dialog:pickDirectory` | An absolute string without NUL/newlines may seed the native picker. Other values omit that default. No window or user cancellation returns `null`. |
| `views:ensure` | Requires a window, valid `web:` name, `persist:paladin-*` partition and credential-free HTTPS URL. Refusal returns `false`. |
| `views:show` | Shows an existing keyed personal view or follows the existing detach/hide path; returns `true`. |
| `views:setBounds` | Requires finite numeric coordinates and nonnegative finite dimensions. Invalid bounds return `false`; valid bounds update layout. |
| `views:snapshot` | No input; captures the visible personal or agent browser view, or returns `null`. Capture is size-bounded and failure-tolerant. |
| `views:navigate` | Requires an existing valid view name and credential-free HTTPS URL. Refusal returns `false`; navigation failure retains the current best-effort handling. |
| `views:reload` | Reloads an existing keyed view if present; returns `true`. |
| `views:back` | Uses the existing keyed view's history; returns `false` if it cannot go back. |
| `views:forward` | Uses the existing keyed view's history; returns `false` if it cannot go forward. |
| `views:drop` | Destroys/removes an existing keyed view if present; returns `true`. |
| `views:setTheme` | Exact `light` selects light; all other values retain the dark fallback. Updates the shell, native theme and guest backgrounds. |
| `shell:openExternal` | Parses a string of at most 2048 characters; allows credential-free HTTPS, HTTP or mailto links. Invalid input throws before invoking the OS. |
| `window:minimize` | No input; minimizes the current window when present. |
| `window:toggleMaximize` | No input; toggles macOS full screen or other platforms' maximize state on the current window. |
| `window:close` | No input; closes the current window when present. |
| `window:isMaximized` | No input; reads macOS full-screen or other platforms' maximize state, with a `false` fallback. |
| `browser:open` | Requires a valid session ID and string URL before reading tool behavior. The browser service owns URL/egress checks. The current local connection may update private-network policy; lookup failure leaves it unchanged. |
| `browser:action` | Requires a valid session, object request and allowlisted toolbar action. Copies only the existing permitted fields, bounds text to 16000 characters and stamps the trusted user envelope. |
| `browser:control` | Checks `agent`/`user` owner before requiring the session ID; delegates the handoff to the browser service. |
| `browser:show` | Accepts `null` to hide, or a valid session ID. Invalid values throw. |
| `browser:setBounds` | Uses the same finite bounds check as personal views; invalid bounds throw `browser: invalid bounds`. |
| `browser:drop` | Requires a valid session ID, drops that session's browser and returns `true`. |
| `browser:pick` | Requires a valid session ID before starting the element picker. |
| `browser:cancelPick` | Requires a valid session ID before cancelling the picker. |
| `browser:getNotes` | Requires a valid session ID before reading its browser annotations. |
| `browser:clearNotes` | Requires a valid session ID before clearing its annotations. |
| `voice:overview` | No input; lists voice state and discovered models. |
| `voice:start` | Requires a string model ID. The voice service resolves an installed model and checks runtime availability and shutdown state before starting. |
| `voice:stop` | No input; requests stop and returns `true`. The service ignores inactive streams. |
| `voice:cancel` | No input; requests cancellation and returns `true`. The service ignores inactive streams. |
| `voice:openFolder` | No input; opens the app-owned voice model directory rather than a renderer-supplied path. |

The remaining send channel is `voice:audio`. Main requires `Float32Array`;
the voice service accepts only a running stream and 1–32000 samples per chunk.
The main-frame identity check runs before those value checks.

The pure checks live in [`guestPolicy.ts`](../desktop-app/electron/guestPolicy.ts),
[`browserIpc.ts`](../desktop-app/electron/browserIpc.ts),
[`ipcArgs.ts`](../desktop-app/electron/ipcArgs.ts) and
[`remote.ts`](../desktop-app/electron/remote.ts). The service owners are
[`CoreHost`](../desktop-app/electron/coreHost.ts),
[`Sidecar`](../desktop-app/electron/sidecar.ts),
[`BrowserManager`](../desktop-app/electron/browser.ts) and
[`VoiceManager`](../desktop-app/electron/voice.ts).

## Sidecar JSONL decoding

[`decodeHostLine`](../desktop-app/electron/sidecarProtocol.ts) classifies one
line independently of subprocesses, pending calls and timers. It preserves
the current envelope rules: blank lines and unaddressed objects are ignored;
invalid JSON differs from valid JSON scalars or arrays; any string `event` takes
precedence over reply fields; replies retain ID string coercion and require a
boolean `ok`. Success preserves missing/falsy results. Failure retains the
existing string, object-message and fallback error text, including an empty
object message as an actual error.

`Sidecar.handleLine` owns dispatch effects. It retains diagnostic previews of
200 UTF-16 code units, broken-JSON ID recovery, pending-method error text and
settlement/timer cleanup. Parsing errors are classified separately from event
callback or ID-conversion errors; the latter keep their existing propagation.
The byte limit and stream framing remain with `LineSplitter`, and restart,
deadline, backpressure and process ownership remain with `Sidecar`.

Each stdout callback checks its captured child against the Sidecar's current
child before buffering a chunk. Line delivery and overflow handling repeat the
check because a synchronous event callback can replace the child while the
splitter drains that chunk. Retired output cannot publish events, settle current
calls or trigger framing diagnostics/kills. Current-child parsing, diagnostic
text and overflow behavior are unchanged. Tests retain a real fixture stream
and explicitly deliver delayed callbacks; they do not depend on an OS race.

[`contracts/host.d.ts`](../desktop-app/contracts/host.d.ts) owns the existing
loose host types. `sidecar.ts` and `turnNotify.ts` retain their prior type
exports, while transport no longer takes its wire type from notification
formatting. Event payloads and additional fields pass through unchanged.
This is envelope decoding; it adds no stricter nested schema or ID admission
policy.

## Go request ownership and IDE decoding

`main` creates the process's terminal hub and constructs its registry through
`newMethods` in [`methods.go`](../core/cmd/agent-host/methods.go). The dispatcher
receives that map explicitly, and `runHandler` receives the same registry at
execution. Production registries are independent maps, used read-only after
construction. Four terminal handlers bind the supplied hub; no production
global registry or terminal hub is used for lookup or execution. The same hub
is supplied to EOF cleanup and signal handling. Terminal I/O policy and cleanup
ordering remain with their existing owners.

Terminal admission counts registered terminals and in-flight starts against
the existing 32-total/8-per-session limits under the hub lock. It reserves a
slot and records a close generation before spawning outside that lock. Launch
failure releases the slot; success transfers it to an entry in one locked
transition. Capacity errors and their global-before-session precedence remain
unchanged. Close-all advances the generation and signals registered terminals;
publication also retires a process whose admitted generation is older. A racing
start keeps its existing ID response and reader-owned exit/reaping path. There
is no spawn/output join, new wire error or permanent admission seal; a fresh
start after close-all remains allowed. The held-launch Unix test covers this
publication boundary separately from the real-host EOF/SIGTERM checks.

`main` also constructs one
[`protocolOutput`](../core/cmd/agent-host/protocol_output.go) with stdout and
supplies it to the dispatcher and event sinks. Responses, turn/browser events,
PTY output and queued state notices share that instance's frame mutex. Direct
writes retain backpressure; MCP, tools and agent state notices use its
[`outbox`](../core/cmd/agent-host/outbox.go) so their publishers do not wait on
the stream. The queue preserves notice order without adding a total ordering
between independent producers. The caller retains writer lifetime ownership;
write errors remain best-effort without retries. EOF flushes the notice queue
after the existing shutdown waits; signal-driven exit adds no drain or join.
Blocked stdout and the unbounded notice queue remain lifecycle audit items.

Each `rpcMethod` registration owns its handler, run class and turn-start flag.
Dispatch and queued-lane continuation read classification from that same entry;
stop generation checks read its turn-start flag. There are no separate global
name-to-class or name-to-turn-start maps. Zero is reserved as unclassified, and
registration tests reject missing/invalid classes, missing handlers and a
turn-start flag outside the session lane. Unknown wire methods still take the
existing immediate error path. Worker quotas and request/stop ordering are
unchanged.

The ten IDE RPC handlers live in
[`methods_ide.go`](../core/cmd/agent-host/methods_ide.go); the central
[`methods.go`](../core/cmd/agent-host/methods.go) registry holds direct function
references. They retain the shared `handler` signature and `args` accessors.

`ideDiagnose`, `ideSaveFile`, `ideLayoutSet` and `ideFileStatuses` decode typed
parameter structs. Malformed JSON and incompatible types return wrapped
`invalid params` errors before runtime delegation. Empty or null parameters
retain zero values, and unknown fields remain accepted. Diagnostics and saves
use `*string` content: missing/null content is refused, while an explicit empty
string remains valid. Raw layout JSON passes through to runtime validation.

The other six IDE handlers retain field-level decoding: missing or wrongly
typed strings become empty, and missing/wrongly typed flags become false.
This is compatibility behavior, not an object-schema validation guarantee.
Runtime services retain workspace scoping, text/size checks, optimistic file
versions, atomic writes, layout ownership and isolated editor diagnostics.
No registration layer, state owner, worker or dependency was added by the move.

Every IDE file handler that takes a renderer-supplied path (`ideReadFile`,
`ideSaveFile`, `ideFileStatuses`, `ideDiagnose`) resolves it through
`ideFilePath`: the workspace must be absolute, the path must resolve inside it
(`..` and symlinks that leave it are refused) and it must be a regular file.
`ideFileStatuses` also caps one call at 128 files and reports a refused path as
`unavailable`, so a status never reveals whether a file outside the workspace
exists or changed, even when the caller holds its real version. Tests cover
read/save/diagnose/list refusals, and `TestIDEFileStatusRevealsNothing...` and
`TestIDEFileStatusRefusesMoreThanTheCheckLimit` characterize the status call; a
temporary removal of the scope check made the former fail. Other RPC families
(session, provider, memory, hook, agent and browser methods) have not been audited
in this pass.

## Go RPC path and identifier inputs

The renderer supplies session IDs, workspace paths and file names to the Go
host. Audited per input, with the guard and the test that fails if it is removed:

| Input | Guard | Test |
| --- | --- | --- |
| `sessionId` used to find a session folder | `transcript.ValidID`: a UUID with no separators, `.` or `..`; checked in `Load` and the store's other entry points | `TestValidIDMatrix` |
| `sessionImage` path | Must resolve inside the session folder after symlinks, or be a path recorded in that session's transcript or running turn (Codex generated images only by exact recorded path) | `attachments_test.go` (outside path, `../bad`, another session's image) |
| `saveAttachment` name | Metadata only (length and control characters checked); the file is created with `CreateTemp` inside the session, so the name never forms a path | `attachments_test.go` |
| `saveTaggedImage` path | Must be absolute and, by design, may be outside the workspace (a desktop screenshot); only bytes that are really an image are copied, anything else returns no attachment | `TestTaggedImageIsCopiedFromOutsideWorkspace`, `TestSaveTaggedImageCopiesOnlyRealImages` |
| `fileExcerpt` path | Resolved with `ResolveScopedPath` and refused unless inside the session workspace; regular, text and size-limited | `TestFileExcerptShowsLinesInsideTheWorkspaceOnly` |
| `sessionDiff` path | `snapshot.CheckPath` rejects traversal; the file must be one the session changed | `undo_test.go` (`../outside`, unchanged file) |
| `filePreview` path | Absolute only; outside, binary and folder paths report their kind without content | `TestFilePreviewKinds`, `TestFilePreviewRejectsRelativePath` |
| `ide*` file paths | See the IDE section above | IDE tests |
| `fsList` path | Intentionally unrestricted: it is the folder picker and returns names and paths only, never file contents | `runtime_test.go`, `main_test.go` |
| `setWorkspace` path | Trimmed, made absolute and cleaned; must exist and be a folder; empty clears | `runtime_test.go`, `main_test.go` |
| `resolveWorkspace` cwd | Echoes a nonempty `cwd` and otherwise answers the home folder; it touches nothing on disk, and the folder is validated where it is used | none needed |
| `terminalStart` cwd | Absolute, existing and a folder, checked before anything is registered or spawned; a terminal is a user shell, so any folder is allowed | `TestTerminalRefusesAWorkspaceThatIsNotAnExistingAbsoluteFolder` |
| `gitInfo` cwd | Read-only plumbing commands only, run with `-C dir`, `core.fsmonitor=false`, `core.hooksPath` at the null device and `GIT_*` variables removed, so a hostile repository config cannot run | `worktree_test.go` (hook and fsmonitor markers stay unwritten) |
| `fileComplete` query and cwd | The query is lowercased and matched as text (no regular expression or glob), the limit is capped, and a `..` query searches the parent with results flagged `Outside` so the composer can tell | `complete_test.go` |
| `memoryGet` / `memorySet` target and cwd | `ParseTarget` accepts only user, global or project; project memory needs a folder, which becomes one hashed, sanitized directory name under `projects/` (never a path) | `TestMemoryTargetIsAClosedSetAndProjectDirectoriesStayInside` |
| `customGet` / `customSet` / `customReset` id | The id must be a registered item; the file is derived from that item, never from the request; text is size-limited and validated | `TestCustomizationRefusesUnknownIdsAndSkillNames` |
| `skillEnabledSet` name | `skills.ValidName` (no separators, `.`, `..`); a refused name changes no setting | `TestCustomizationRefusesUnknownIdsAndSkillNames` |
| `hooksSetConfig` scope and cwd | Only `global` and `folder`; the file path comes from the scope and cwd, the text must parse, and folder hooks are trusted only for the exact text written | `TestSetConfigRefusesAnUnknownScopeAndWritesNothing`, `TestSetConfigValidatesAndTrustsOwnEdits` |
| `hooksTrust` path and fingerprint | The path must be one of the folder's own hooks files, and trusting needs the fingerprint of the content the user reviewed, so a file changed after review is refused | `TestTrustRejectsUnknownPaths`, `TestHooksTrustNeedsTheReviewedContent`, `TestFolderHooksNeedTrustPinnedToContent` |
| `mcpConfig` / `mcpSetConfig` / `mcpSetEnabled` / `mcpRemove` / `mcpAdd` scope and cwd | The scope is `global` or `folder`; a folder scope needs a folder; the file path comes only from them. `SetConfig` validates the text before writing, and a config written in the app is trusted for exactly that text | `TestManagerRefusesAnUnknownScopeOrAFolderScopeWithoutAFolder`, `TestManagerSetConfig` |
| `mcpTrust` cwd and fingerprint | Needs a folder; trusting needs the fingerprint of the content the user reviewed, so a file changed after review is refused; revoking needs no fingerprint | `TestTrustNeedsTheReviewedContent` |
| `mcpRestart` name | Looks a running server up by key and reads no file; an unknown name is refused | `TestManagerRefusesAnUnknownScopeOrAFolderScopeWithoutAFolder` |
| MCP server `name` | A JSON key in `mcp.json`, never joined into a path; exposed to the model as `mcp__<server>__<tool>` with unsafe characters replaced and length bounded | `store_test.go` (`exposedName`) |
| `mcpParse` text | Parsed only; nothing is run or written | `parse_test.go` |
| `addProvider` / `updateProvider` input | `ValidateProviderInput`: a one-word name without separators, an `http(s)` URL, a key for new providers and a known API type; the key goes to the key store, never into `providers.json`. Provider configuration itself was read, not changed | `TestValidateProviderInput` |

Not yet audited input by input: the turn, approval, question, subagent, side-chat,
job, budget, compaction, thinking, worktree, undo and Codex/Claude catalog
methods. They take session or turn identifiers and free text for the model; each
needs its own pass. The MCP methods were also audited separately
for parameter encoding.

## MCP request decoding

The nine MCP wire handlers live in
[`methods_mcp.go`](../core/cmd/agent-host/methods_mcp.go); their registrations and
execution policy remain in `methods.go`. They retain the shared `handler`
signature and receive the runtime per call. Configuration, trust, persistence,
server startup and cleanup remain with the runtime and MCP manager.

`mcpAdd` decodes the whole parameter object into typed fields. Incompatible
JSON types return wrapped `invalid params` errors before runtime access. Empty
or null parameters retain zero values and reach the existing `no servers to add`
validation; unknown fields remain accepted. The other eight handlers retain
lenient field accessors: missing or wrongly typed strings become empty, and
missing/wrongly typed flags become false. In particular, `mcpParse` passes empty
text to the snippet parser and preserves its existing error. Parsing alone does
not save configuration or launch a server. The extraction adds no stricter
schema, new dependency or registration layer.

## MCP parameter encoding

Outgoing MCP requests and notifications share the checked `marshalMessage`
encoder in [`client_rpc.go`](../core/internal/mcp/client_rpc.go). Parameter
encoding failures return before transport send, with method context and a
wrapped cause. Previously the parameter helper discarded its encoding error and
the client sent a frame with no `params`, including for malformed raw tool
arguments. Local validation failure does not retire the client or leave a pending
request, and the next valid request can still complete.

Nil parameters remain omitted; typed nil and raw null remain JSON null. Empty
objects/arrays, false, zero, empty strings and raw JSON retain their established
wire bytes. Requests still allocate their ID before encoding and use the existing
deferred pending cleanup; a retired client's error retains precedence. Unit cases
pin valid frames and post-error IDs, and a real local HTTP case verifies malformed
`CallTool` arguments never reach the server while a following valid call succeeds.
No Desktop IPC channel, host RPC registration or MCP method shape changes.

## Pushed desktop events

Main and preload share the five-channel `DesktopIpcEvents` map. Main calls
[`sendDesktopEvent`](../desktop-app/electron/desktopEvents.ts) with an explicit
destination; preload's typed subscriptions use the same map. The adapter
retains synchronous transport invocation, receiver binding and payloads. An
absent destination drops delivery. Other failures propagate to the caller's
existing catch or uncaught path; there is no central retry or error suppression.

| Channel | Payload and current delivery policy |
| --- | --- |
| `agent:event` | Opaque host/browser/lifecycle payload. Host text/reasoning keep their existing 16 ms coalescing through `HostEventBuffer`; browser and host lifecycle callbacks retain their direct paths. Host/browser forwarding catches reload errors; restart/failure callbacks retain their existing propagation. |
| `app:open-session` | Session ID string. A notification restores/shows/focuses the current window before sending. With no window, the existing pending-open slot and window creation path apply. |
| `views:state` | Personal-view name, URL, title and back/forward booleans. The producer keeps its window/guest checks, tracked-URL update and destruction-error catch before/during the snapshot send. |
| `voice:event` | Shared `VoiceEvent` payload. Resolves the current live window for each delivery and catches reload errors. |
| `window:resized` | No payload. Existing maximize/full-screen listeners resolve `win` at callback time; their error behavior is unchanged. |

The adapter has no window cache, queue, timer or listener to dispose. Choosing
the destination remains with each caller, including after macOS window
recreation. The compiler checks channel direction, argument counts and known
notification/view/voice payloads. Host events remain `unknown`; their
per-feature decoding and the renderer's existing public bridge types are
unchanged. These declarations add no runtime filtering or sanitization.

Main's lint configuration rejects direct `webContents.send` access, including
optional chaining and quoted properties. It does not track arbitrary aliases
or replace IPC runtime validation.

## Voice worker events

[`VoiceManager`](../desktop-app/electron/voice.ts) receives utility-process
messages as `unknown`. After the existing current-child and timed-out-child
checks, [`isVoiceEvent`](../desktop-app/electron/voiceEvents.ts) validates the
shared five-event contract before lifecycle handling or desktop event delivery.
It accepts non-array objects with `ready`, `line`, `stopped`, `cancelled` or
`error`; optional `id`, `text`, `message` and `dir` fields are strings,
`index`, `latencyMs` and `arch` are numbers, and `complete` is boolean.

Missing/undefined optional fields retain their existing meaning. Valid packets
keep their original values and identity, including empty strings, zero, false
and extension data. Malformed packets are ignored before they can settle a
load, end a take, rearm idle cleanup or reach subscribers. Current-worker errors
retain the existing optional-message fallback. This checks packet shape;
same-worker stream correlation and exit joining remain separate lifecycle
review items.

## Agent-host browser requests

[`createHostEventDelivery`](../desktop-app/electron/hostEventDelivery.ts) consumes
`browser/request` events before renderer delivery. It retains the existing
string checks for `id`, `sessionId` and `action`, copies the envelope and forces
`fromUser: false`. Other browser fields retain service-owned validation.
Remote connections still force `privateNetwork: false`; `open`/`new_tab` with a
string URL use the existing local/private-address refusal policy.

Each valid request captures a process-bound invoker before browser work starts.
Main obtains it from `Sidecar.bindCurrentProcess`, which retains the current
child object and rejects with `agent-host process changed` if it has been
replaced or retired. A reply, including image/file bytes, cannot follow a
connection switch or child restart. Later requests bind the new current child.
An unavailable origin fails through the existing reply diagnostic, without
retrying against another host. Regular `Sidecar.invoke` continues to select
the current child for fresh requests. The stdout source checks above prevent a
late retired callback from starting browser work against a replacement child.
Pipe disposal and callback lifetimes remain separate audit items.

Controlled-host tests exercise the real main-process wiring and delivery module,
including a deferred result settled after connection replacement. Real Node
child fixtures also restart one Sidecar and reuse a browser request ID: only
the fresh result reaches the replacement child. The native
streaming test verifies browser `tabs` through the real Go host, Electron manager,
reply RPC and model tool result; internal browser requests do not reach the
renderer. It uses an isolated profile and loopback model fixture.

## Agent browser prompt

Agent browser pages load a separate sandboxed
[`browserPreload.ts`](../desktop-app/electron/browserPreload.ts), which exposes
only `__paladinPrompt` and installs `window.prompt` wherever Electron loads it.
It has no desktop bridge, generic IPC, filesystem or process capability.
[`browserPrompt.d.ts`](../desktop-app/contracts/browserPrompt.d.ts) declares
its single synchronous channel and nullable string reply separately from
the desktop channel set. Type-only imports add no sandbox runtime dependency.

The preload retains nullish defaults, string coercion and UTF-16 slicing:
16000 code units for the message and 2000 for its initial value. Main's
[`registerBrowserPrompt`](../desktop-app/electron/browserPrompt.ts) binds
`ipc-message-sync` to one guest `WebContents`. Other channels return `null`
before consulting activity. Missing activity, nonstrings and oversized
inputs also return `null`; main does not rely solely on preload normalization.

The activity getter reads the current entry at delivery time, so registration
can precede Playwright attachment. An accepted prompt defers its synchronous
reply to `BrowserPageActivity`: accept returns a string bounded to 16000 code
units; dismissal returns `null`. Duplicate pending prompts are dismissed, and
page teardown closes its pending dialog before destroying the view. This
listener follows the guest contents lifetime, rather than registering an
app-wide `ipcMain` capability. Subframe prompts retain the same page-scoped
receiver when Electron loads the preload; they do not gain access to
main-window channels. The preload has no main-frame guard. This does not
guarantee injection into every iframe: the native `srcdoc` fixture reports
`prompt() is not supported` with the committed baseline as well as this
extraction. That existing limitation is unchanged.

## Browser page picker

[`BrowserManager`](../desktop-app/electron/browser.ts) owns page lookup, active
pick promises, cancellation event names and annotation persistence. Its
`pickPage` sends the standalone
[`pickBrowserElement`](../desktop-app/electron/browserPicker.ts) callback to
that Playwright page with only the event-name string as its argument. The
module's only import is a shared type; the emitted callback has no runtime
module dependencies or new preload/IPC capability.

The callback owns the page DOM overlay and its listeners. It retains the
existing selector construction, click suppression, annotation-editor Escape
exception, palette and 160-code-unit text/label limits. Click, Escape or the
cancel event removes the overlay/listeners and resolves the existing
`BrowserElement | null` result. Host cancellation still waits up to five
seconds for setup before sending the event, then waits for the callback's
completion; no overall picker deadline or new teardown policy was added.

## Verification and scope

Node tests cover preload exposure, shared channel signatures, trusted caller
identity/window replacement, browser decoding and all ten browser handlers.
The [browser handler tests](../desktop-app/scripts/browser-ipc.test.mjs) establish validation order, request-ID allocation,
delegation, live connection-policy reads and unchanged error behavior. They run
without Electron or browser implementation imports.

The [native IPC regression](../desktop-app/e2e/mainIpcElectron.spec.ts) checks the real preload/main/sidecar path before
and after window recreation, including rejected browser actions, invalid
session/bounds inputs and the personal-view bounds refusal result. It also
checks that Node APIs and the privileged bridge are absent from the visual
iframe. Concurrent local connection switches also verify candidate retirement
through real process IDs, saved selection/permissions and a live ping after
handoff. The native browser smoke covers browser behavior and network isolation
separately. A stub-renderer test alone does not establish these native checks.

Node checks characterize the guest preload, prompt validation, receiver lookup,
replies and page-activity cleanup. They first ran against the inline handler;
after extraction they invoke the registration module directly. The native
browser smoke also checks absence of desktop/Node capabilities in a `srcdoc`
iframe, top-level prompt acceptance/dismissal, and closing/reopening a page
with a pending prompt.

Pushed-event checks connect the actual preload to the main-side adapter and
cover all five channels, exact arguments, detachment and native-event hiding.
They also check missing destinations, synchronous failure propagation and
transport receiver binding. The native IPC test verifies resize delivery and
unsubscribe before and after recreating the macOS window; the native host
streaming test verifies real sidecar event ordering separately.

This inventories desktop entry points and the synchronous guest prompt, not
every downstream Go RPC parameter, guest binding, pushed event or shutdown path.
Keep those contracts
and the [resource lifetime map](RESOURCE-LIFETIMES.md) in scope for the wider
audit. Preserve existing errors and fallbacks when moving validation; shared
types or a green inventory alone do not prove runtime validation.

The [native voice test](../desktop-app/e2e/voiceElectron.spec.ts) separately
exercises the actual preload, main-process VoiceManager and utility worker
with the vendored WASM model. It sends synthetic silence, observes ready,
stopped and cancelled events, verifies warm worker reuse and checks worker
termination after app quit. It requires prepared local voice assets and does
not request microphone access. Controlled-worker Node tests cover retired
messages across replacement/disposal and timed-out loads across retry; the
native test establishes the live IPC and worker path, not deterministic
delivery of stale messages.

Native Electron specs seed a temporary local default provider before launch.
The renderer's automatic startup catalog refresh therefore uses a loopback
fixture, including before the streaming spec configures its provider through
the bridge. Catalog-only fixtures own their server until Electron closes;
cleanup closes connections and removes temporary data even after test failure.
This changes test setup only and avoids refreshing shipped remote catalogs.
