# AGENTS.md

Paladin is an AI coding agent desktop app: a Go core (the "agent-host" sidecar) that
runs agent turns, tools, MCP servers and permissions, plus an Electron desktop UI. The
two halves talk over **one JSON object per line** on stdio — no HTTP, no SSE, no
WebSocket. `README.md`, `core/README.md` and `desktop-app/README.md` describe the architecture;
`desktop-app/PROTOCOL.md` is the wire spec.

## Layout

| Path | What lives there |
|---|---|
| `core/cmd/agent-host/` | Sidecar entry point, JSONL dispatcher and the RPC table (`methods.go`) |
| `core/internal/agent/` | The per-turn agent loop, retries, compaction, tool batching |
| `core/internal/runtime/` | Turn hub (scheduling), sessions, subagents, MCP wiring, undo, worktrees |
| `core/internal/tools/` | Built-in tools (`read/write/edit/shell/grep/glob/list/ask/browser/web_fetch/visual/todo`) |
| `core/internal/inference/` | Model providers and streaming |
| `core/internal/permission/`, `redact/` | Tool-level permission gate and stored-key masking |
| `core/internal/transcript/`, `session/`, `memory/`, `atomicfile/` | Persistence |
| `core/internal/{hooks,lsp,mcp,skills,commands,prompt}/` | Plug-in surfaces |
| `core/internal/harness/`, `core/internal/codex/` | External coding agents: the adapter contract and the Codex adapter (`harness/codexadapter`, pure translation), and Codex's app-server client |
| `desktop-app/src/adapters/` | Agent UI: the shared question card and one folder per agent (`codex/`); see `docs/AGENT-ADAPTERS.md` |
| `desktop-app/electron/` | Electron main + preload: spawns the sidecar, IPC bridge, `WebContentsView`s (web tabs + local browser) |
| `desktop-app/src/core/` | `api.ts` (the single bridge seam), `state.ts`, `dom.ts`, `format.ts`, `types.ts` |
| `desktop-app/src/features/` | 50 feature modules, one concern each (`chat`, `live`, `turnView`, `sessions`, `sidePane`, `web`, …) |
| `desktop-app/src/styles/` | Tailwind v4 theme (`base.css`) + one sheet per feature |
| `desktop-app/e2e/` | 60 Playwright specs + `paladin-stub.js` (a fake `window.paladin`) |
| `desktop-app/PROTOCOL.md` | The wire spec; the READMEs describe the architecture |
| `core/bin/`, `desktop-app/{dist,dist-electron,release}/` | Build output — never committed |

CI is outside the current roadmap. `make check` runs the local `make lint` and
`make test` gates in order, stopping on failure.

## Commands

Install (Go needs no step; deps resolve on build):

```sh
cd desktop-app && pnpm install
```

Dev loop (builds the Go sidecar, Electron main, then Vite + Electron):

```sh
make app-dev      # = voice + core build + pnpm build:electron + pnpm dev
make              # same, it is the default goal
make voice        # fetch the Moonshine WASM runtime + Tiny model, install the worker
make voice-all    # also fetch the Small and Medium dictation models
```

Voice assets live in `desktop-app/voice/`: the compressed WebAssembly runtime
(`runtimes/moonshine-voice-wasm.tar.gz`) and the Tiny model (`models/`) are
committed, so `make voice` is fully offline and needs no C++ compiler on any
platform. The same WASM build runs on Linux, macOS and Windows. The extracted
`wasm/`, the copied worker and the notices are gitignored. `make app` and
`make app-dev` run `make voice` first; an offline checkout still builds, with
the microphone button disabled if the runtime could not be produced. Models
are swappable at runtime: any directory under `voice/models/` or
`<data>/voice/models/` with a `model.json` appears in the composer's model menu.

Build a release (static stripped sidecar + electron-builder → `desktop-app/release/`):

```sh
make app                          # runs make clean first
cd desktop-app && pnpm build:renderer  # renderer only
```

Lint / format / type-check:

```sh
make lint         # golangci-lint + deadcode, then eslint + knip + prettier --check
make check        # local lint and test gates, stopping on failure
make fmt          # golangci-lint fmt (gofmt+goimports), then prettier --write
cd desktop-app && pnpm typecheck  # tsc src+electron, then tsc -p e2e/tsconfig.json
```

Tests:

```sh
make test         # go test ./...  then  pnpm typecheck + tsc electron + playwright test
cd core && go test ./...
cd desktop-app && pnpm exec playwright test
```

Single test:

```sh
cd core && go test ./internal/agent -run TestDoomLoopBlocksThirdIdenticalCall -v
cd desktop-app && pnpm exec playwright test e2e/chat.spec.ts     # one spec file
cd desktop-app && pnpm exec playwright test -g "sending a message"  # one test by name
```

`make` expects `golangci-lint` and `deadcode` in `$(go env GOPATH)/bin`; override with
`make lint GOLANGCI_LINT=… DEADCODE=…`.

Protocol smoke tests without the UI:

```sh
cd core && go build -o bin/agent-host ./cmd/agent-host
printf '%s\n' '{"id":1,"method":"ping","params":{}}' | core/bin/agent-host
cd desktop-app && ./node_modules/.bin/electron . --smoke-test --headless --disable-gpu --no-sandbox
```

## Conventions

**The RPC contract is co-owned.** `core/cmd/agent-host/methods.go` and
`desktop-app/PROTOCOL.md` must both change together — `TestEveryDocumentedMethodIsRegistered`
fails if a documented method is unregistered *or* a registered method is undocumented.
Adding a UI-facing call means: table entry, PROTOCOL.md row, a wrapper in
`src/core/api.ts`, then the feature module. JSON on the wire is camelCase
(`SessionInfo`, `TurnInfo`, …).

**stdout is reserved for JSONL.** Anything the core prints to stdout corrupts the
protocol; use stderr or the `logging.go` logger.

**Renderer.** Vanilla TypeScript + hand-rolled DOM — there is no React/Vue/Svelte
anywhere, and no router (screens are divs toggled with `hidden`/`flex`). Shared mutable
state lives in the single `src/core/state.ts` object, mutated directly to keep modules
cycle-free. `src/core/api.ts` is the only place allowed to call `window.paladin.invoke`;
feature modules go through it. Event routing lives in `src/features/live.ts`; hidden
sessions keep compact turn data without building chat rows. `turnView.ts` creates its
renderer on mount and ignores any event with `seq <= lastSeq` so a re-attach never
double-paints. Coalesce delta paints to one per ~50 ms, preserve completed Markdown
blocks, and paint only the changing tail. Hidden views catch up when shown. Sidebar
activity uses keyed subscriptions; catalog changes reconcile keyed rows. Transcripts are paged:
`attach` returns a `HistoryPage`, older rows come from `sessionHistoryPage`, and a
finished turn fetches only `sessionImages` instead of the whole transcript. The derived
`messages.index.json` stores turn offsets and rendering metadata, avoiding full
transcript decoding for cold page and image reads; legacy sessions build it once.

**Browser surfaces.** There is no separate Chat window. Websites are tabs in the agent
side pane (`src/features/sidePane.ts`): the title-bar **Web** menu (`src/features/web.ts`)
opens saved sites or any `https:` address, beside the agent in split layout or full width
in the tabs layout. Web tabs share one persistent `persist:paladin-sites` partition, so
logins and Google SSO survive restarts. Each open tab keeps its renderer alive while
hidden; closing the tab (or reloading the renderer) destroys the view. `views:state`
feeds the live page title, address bar and back/forward buttons. The agent's **local
browser** is a separate `browser` pane with tabs/popups sharing an empty per-session
in-memory profile, the element picker and pass-to-agent. The browser also supports
iframe targeting, transfers, dialogs, diagnostics, viewport emulation and explicit
user/agent handoff; see `docs/AGENT-BROWSER.md`. Conversation `https` links open web tabs; localhost
links open the local browser. The local browser has no remote-debugging port: Playwright's
`connectOverCDP(transport)` talks to `electron/cdpBridge.ts`, which forwards CDP to each
agent-browser page's `webContents.debugger` and answers the browser-level calls itself.
Only registered agent-browser pages exist for it; never re-add `remote-debugging-port`
(it would expose the privileged main window to any local process). `make app-dev` users
can check it with `electron . --smoke-browser`.

**Styling.** Tailwind v4 with CSS-first `@theme` tokens in `src/styles/base.css`. New
sheets must be imported into `src/styles.css` — cascade order is load-bearing (later
files override earlier ones).

**Go.** Every file write goes through `core/internal/atomicfile` so a crash leaves old or
new content, never a torn file. Errors are returned, not logged and swallowed. `gofmt` +
`goimports` are enforced; `errcheck`, `govet`, `staticcheck`, `gocritic`, `errorlint`,
`nilerr`, `wastedassign` are on (test files are exempt from errcheck/unparam/gocritic/errorlint).

**TypeScript.** `strict`, plus `noUnusedLocals`/`noUnusedParameters`. ESLint is
type-aware and strict about promise handling: `no-floating-promises` and
`await-thenable` are errors, `eqeqeq` requires `===` (null check excepted), `no-empty`
disallows empty catch blocks, and type imports must be inline (`import { type Foo }`).
`knip` treats only `src/styles.css`, `electron/main.ts`, `electron/preload.ts` and
`e2e/**/*.spec.ts` as entry points — a new entry point must be added to `knip.json` or
knip reports it as unused. Prettier: 120 columns, trailing commas everywhere.

**Tests.** Go tests are plain `TestXxx` funcs with `t.Fatalf` assertions and
`t.Setenv` for env; there is no `t.Parallel()` anywhere in the repo, so keep new tests
serial. Playwright specs drive the real renderer with the fake bridge from
`e2e/paladin-stub.js` and reach into the UI through its real selectors (`#promptInput`,
`#messages`, `#sidebar`); `e2e/drawer.ts` shows the shared helper pattern.

## Gotchas

- **`PALADIN_DATA_DIR`** relocates the whole data directory (`core/internal/config/config.go:52`).
  Default is the OS config dir + `/paladin`. Anything that writes config, sessions, memory or
  snapshots lands there, not in the repo.
- **`PALADIN_KEYSTORE=memory`** keeps provider keys in memory; the sidecar tests rely on it to
  stay hermetic (`core/internal/runtime/runtime.go:139`). Without it, keys go to the OS keychain.
- **`PALADIN_SNAPSHOTS=off`** disables undo snapshots (`core/internal/runtime/undo.go:585`);
  snapshots are a hidden git repo under the data dir, never `.git` in your workspace.
- **`PALADIN_E2E_BROWSER`** picks the Playwright browser; fallback order is that var, then
  `/usr/bin/brave-browser`, then Playwright's Chromium, then any cached headless shell.
- **Web tabs belong to a session.** Opening the Web menu with no open session shows a toast;
  open tabs are not restored across app restarts (the saved site list and logins are). Web
  tabs accept only `https:`; `localhost` and local apps stay in the separate local browser.
- **Agent shell commands run as jobs.** Each command streams its output to `<session>/tmp/<job>.log`;
  a foreground call waits 120 s and then hands a still-running command to the background with a job id.
  There is no `wait` action (it was removed because the model re-waited in a loop, one LLM call per round):
  an auto-backgrounded or `background: true` job reports its completion and wakes an idle session, and while
  it runs `core/internal/runtime/jobs.go` samples the log size every 30 s with no model call. It adds a notice
  with the last 5 log lines (`last_output`) only for a reason: hourly while the log grows (`job_progress`),
  after 10 min of silence (`job_stalled`), and after 30 min (`job_stuck`, the last until it prints again).
  Nothing is killed on a timer or on silence — only `cancel` (or the user, from the running-jobs panel) stops one.
  The foreground yield answer carries `output` with the last 5 lines of the log, so the model can tell a
  working command from a stuck one; it is a bounded read of the log's tail, not the whole file. A `status` check returns no output.
  When a command exits, any processes it left in its process group are killed, and on Linux every child
  carries `Pdeathsig=SIGKILL` (hooks, MCP and LSP servers too). Starting a server with `&` no longer
  survives the call — use `background: true`. Commands run at the same CPU priority as the user's
  terminal. Resource figures come from `/proc` on Linux and `ps` elsewhere, and CPU is a rate between
  samples, not `ps`'s lifetime average.
- **Port 5173 is fixed** (`strictPort` in `vite.config.ts` and the Playwright `webServer`).
  Vite fails rather than picking another port.
- **Provider dialects:** standalone `ApiTypeAnthropic` and `ApiTypeGoogle` templates return
  an unimplemented error. Provider-specific routing can use Responses, Anthropic Messages
  and Google wire implementations; see `core/internal/inference/`.
- **Tool permissions**: native execution has no OS sandbox and there are no modes or rules.
  Agents run with full access; `core/internal/permission/` is a guard that asks once (once/deny)
  before wipe-style deletes, exposing ports and credential theft or persistence. Old
  `read-only`/`auto` values are accepted and ignored. External agents (Codex, Claude Code) run
  wide open under their own managed policy. Browser isolation remains separate.
- **Never commit** `core/bin/`, `core/agent-host`, `desktop-app/{node_modules,dist,dist-electron,release}/`,
  `test-results/`, `playwright-report/`, `.vite/`, or `tmp/`. Root `.gitignore` covers `core/bin/`,
  `tmp/`, `.idea/`; `desktop-app/.gitignore` covers the rest.
- **`desktop-app/release/` and `tmp/` currently exist untracked** in some checkouts (builder
  artifacts and screenshots). Leave them alone; they are output, not source.
- Windows `.exe` naming, `CGO_ENABLED=0` and `-trimpath` are all handled by the Makefile —
  cross-platform packaging goes through `make app`, not ad-hoc `go build`.
