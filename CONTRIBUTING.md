# Contributing to Paladin

Start with the [system map](README.md), then the [core](core/README.md) or
[desktop](desktop-app/README.md) guide for the area you are changing.
[AGENTS.md](AGENTS.md) contains repository conventions;
[PROTOCOL.md](desktop-app/PROTOCOL.md) defines the desktop/host contract.

## Set up and run

Use the Go version declared in `core/go.mod` and the existing approved
Node/pnpm toolchain. On the macOS development environment, use the active
`nvm`-managed Node installation. Go, Node and npm dependencies must resolve
through the existing approved internal Artifactory configuration. Do not change
registries, authentication or proxy settings to make an installation succeed.

With Go, Node, pnpm and GNU make available, install the desktop dependencies:

```sh
cd desktop-app
pnpm install --frozen-lockfile --prefer-offline
```

From the repository root, start the desktop development loop:

```sh
make app-dev
```

This prepares the vendored voice runtime, builds `agent-host` and Electron,
then runs Vite on the fixed port 5173 and starts Electron. The default voice
archive and Tiny model are vendored. Optional voice models are a separate
`make voice-all` step and can require network access.

## Build, format and check

Run these commands from the repository root:

```sh
make fmt
make check
```

`make check` runs `make lint`, `make hygiene` and `make test`, stopping on failure.
`make hygiene` is offline: `go mod verify` checks module checksums against the
local cache, and `desktop-app/scripts/secret-scan.mjs` reports credential-shaped
values in tracked files by file and line, never printing the value. The
redaction tests' fake fixtures are allowlisted in that script. It is a pattern
check, not a history scan or a vulnerability audit; run an approved scanner when
one is available.
The individual gates are also available when checking a focused change.
`make fmt` applies Go formatting/import ordering and Prettier. `make lint`
runs golangci-lint, Go dead-code analysis, ESLint, knip and Prettier checking.
The Go lint tools are expected in `$(go env GOPATH)/bin`; the Makefile accepts
`GOLANGCI_LINT` and `DEADCODE` overrides for existing installations. Use the
approved internal sources if tools or dependencies are missing.

`make test` runs the Go suite, builds the sidecar, checks TypeScript, runs the
Node unit and build-helper tests, compiles Electron and runs Playwright. Native
Electron tests require a working desktop environment; tests that listen on
localhost require that capability in the execution environment. Live provider
tests are opt-in and are not covered by a default green run.

For a release build, run `make app`. It cleans generated outputs, builds the
release sidecar and packages the desktop into `desktop-app/release/`. To build
only the renderer, run `pnpm build:renderer` inside `desktop-app/`.

## Test the boundary you change

| Change | Focused check |
| --- | --- |
| Go package | In `core/`, `go test ./internal/<package>`; use the race detector for concurrency changes. |
| Codex transport or adapters | In `core/`, test `./internal/codex`, `./internal/harness/codexadapter` and the relevant runtime integration tests. |
| LSP connections and diagnostics | In `core/`, `go test -race ./internal/lsp`; rebuild the sidecar and run the opt-in real IDE check below. |
| Preload, privileged IPC or renderer import rules | In `desktop-app/`, `pnpm typecheck` and `pnpm test:unit`; native window recreation is covered by `e2e/mainIpcElectron.spec.ts` on macOS. |
| Host-event streaming | In `desktop-app/`, `pnpm test:unit`; rebuild the sidecar and Electron, then run `e2e/hostEventsElectron.spec.ts` through Playwright. It uses a loopback fake model. |
| Agent browser requests and lifecycle | In `desktop-app/`, `pnpm test:unit` and `pnpm test:browser`; the latter rebuilds Electron and runs the isolated native browser smoke. Leave the live variant opt-in. |
| Packaging helpers | In `desktop-app/`, `pnpm test:build` and the affected build. |
| User interaction | In `desktop-app/`, run the relevant `pnpm exec playwright test e2e/<feature>.spec.ts` checks. |

Prefer unit tests for pure/domain behavior and integration tests for process,
storage and protocol boundaries. Reserve new end-to-end tests for critical
user flows. Keep existing tests, and characterize risky behavior before
refactoring it. A stub-renderer test does not prove native integration or live
provider behavior. Report checks that failed, were skipped or were not run.

After building `core/bin/agent-host`, run the real IDE check from
`desktop-app/` with
`PALADIN_IDE_REAL_HOST=../core/bin/agent-host pnpm exec playwright test e2e/ide-real.spec.ts`
(use the `.exe` path on Windows and your shell's environment-variable syntax).
It uses a local fake language server, real file/terminal RPCs and temporary
app data; no model provider is needed.

Tests should use temporary data and fake providers/processes. For manual
isolated runs, `PALADIN_DATA_DIR` relocates application data and
`PALADIN_KEYSTORE=memory` avoids storing keys in the OS keychain. Never use a
developer's real conversations, credentials or provider account as a fixture.

## Preserve the architecture

Decisions that are not obvious from the code are recorded in
[`docs/adr/`](docs/adr/README.md); read them before changing the transport, the
renderer's structure, the browser bridge or shutdown ordering, and add a record
when a change would otherwise be re-litigated.

- Keep renderer calls behind `src/core/api.ts`. Node, Electron, filesystem and
  process implementations stay outside the renderer; shared desktop types live
  in `desktop-app/contracts/` and do not import implementations.
- Keep main/preload channel signatures in `desktop-app/contracts/desktopIpc.d.ts` aligned
  with the public `PaladinBridge` capabilities. `pnpm test:unit` includes
  compiler checks for invalid channels, arguments, replies and message directions.
- TypeScript declarations do not validate IPC. Keep main-frame checks and
  runtime argument validation at the privileged handler boundary. The
  [desktop IPC inventory](docs/IPC-BOUNDARIES.md) maps channels to those checks
  and their service owners; keep it aligned when capabilities change.
- Preserve JSONL method names, fields, event ordering, error behavior and
  stored formats during refactoring. RPC table and protocol documentation
  changes must agree; stdout is reserved for protocol lines.
- Use `core/internal/atomicfile` for durable Go writes. Give goroutines,
  channels, subscriptions and child processes an explicit owner and shutdown
  path. Preserve required background lifetimes rather than attaching every
  operation to a short-lived request context.
- Keep dependencies concrete unless an interface solves an actual boundary.
  Constructors must initialize usable objects. Explain non-obvious ownership,
  compatibility constraints and intentionally ignored cleanup errors.

Keep `go.mod`, `go.sum` and `pnpm-lock.yaml` consistent when dependencies change.
Do not introduce dependencies for behavior the existing code can express
clearly. Review unused dependency findings and vulnerability/secret-scan
results from the approved tooling available in your environment. CI is outside
the current roadmap; these gates run locally and do not assume a CI runner.

## Review and handoff

Describe the concrete problem, resulting structure and evidence that behavior
is preserved. Include relevant tests/builds and any limits of verification.
Review correctness, failure handling, ownership and compatibility; let the
configured tools handle formatting. Keep the architecture and build/test
documentation aligned with the change.

Never commit secrets, credentials, personal data, local environment files,
generated binaries, dependency trees, packaged apps, test reports or `tmp/`.
Do not change an unrelated working-tree edit while preparing a focused change.
