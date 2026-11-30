# Agent browser

The agent browser runs in Electron's Chromium and stays separate from personal
Web tabs. Each chat has an in-memory profile shared by its agent tabs, including
popups. Chats cannot target each other's tabs or read each other's downloads.
Paladin's existing palette and annotation workflow are retained.

## Controls

The browser pane has a tab strip, back/forward/reload, a URL bar, viewport presets,
console/network observations and **Take control / Return to agent**. Pending
JavaScript dialogs appear above the page with accept/dismiss controls; prompts
also have a text field. **Comment** and **Pass to agent** retain the existing
on-page annotation workflow.

The agent can hand off with `{"action":"handoff"}`. During handoff its browser
calls are refused, apart from listing tabs. The user can keep browsing with the
page and trusted toolbar, then explicitly return control. This is per chat.

## Tool actions

Existing `open`, `snapshot`, `click`, `fill`, `press`, `hover`, `select`, `wait`,
`screenshot`, `back`, `forward`, `reload` and `close` calls keep working.

| Action | Arguments and behavior |
| --- | --- |
| `tabs` | Lists ids, titles, addresses and the active tab. |
| `new_tab` | Opens `url` in a new tab; creates the initial tab when needed. Maximum 12 tabs per chat. |
| `switch_tab`, `close_tab` | Use `tab_id` from the tab list; closing without an id closes the active tab. `close` closes the whole chat browser. |
| `frames` | Returns `frame_path` selectors, outermost first, for nested iframe targeting. |
| `scroll` | With `delta_x`/`delta_y`, scrolls the document; with a locator, brings that element into view. |
| `check`, `uncheck` | Set a checkbox or radio control through a locator. |
| `drag` | Drags a locator to `target_selector` in the same frame. |
| `upload` | Sets a file input from absolute `file_paths` on the core host. Up to 8 regular files, 8 MiB combined. |
| `downloads` | Lists download ids, names, states and received byte counts. |
| `download` | Saves the completed `download_id` in the owning core session and returns its path. Maximum 8 MiB per file, 16 retained downloads per browser lifetime. |
| `diagnostics` | Returns up to 100 console/page-error entries and 100 network observations per page; entry text is bounded. |
| `dialog` | Answers a pending dialog using `accept` and optional prompt `text`. With no dialog pending, arms a one-shot response for the next dialog. |
| `viewport` | Sets `width`/`height` (240–3840 CSS pixels), plus optional `mobile` device metrics and touch emulation. This does not simulate a different browser engine. |
| `handoff` | Gives the browser to the user until they return control in the toolbar. |

Most actions accept `tab_id`; omission targets the active tab. Snapshots and
element actions accept `frame_path`. Prefer roles and accessible names from a
snapshot; CSS/Playwright selectors remain available. `wait_state` accepts
`visible` (default), `hidden`, `attached` and `detached`.

```json
{"action":"frames"}
{"action":"fill","frame_path":["#checkout"],"role":"textbox","name":"Name","text":"Ada"}
{"action":"check","frame_path":["#checkout"],"role":"checkbox","name":"Accept"}
{"action":"viewport","width":390,"height":844,"mobile":true}
{"action":"screenshot"}
{"action":"viewport","width":1200,"height":800,"mobile":false}
```

A click that opens a dialog returns its message without locking the session's
action lane. Answer the dialog instead of repeating the click. Electron's native
alert/confirm flow and a bounded, isolated preload rendezvous for `prompt` both
use the same response controls.

## Boundaries and storage

Opening a site adds it to that chat's navigation scope. Links and popups stay
within explicitly opened sites; an `about:blank` popup inherits its opener's
resource policy. Existing DNS/address checks and the private-network setting
remain in force. No remote-debugging port is opened: only registered agent pages
are visible to Playwright's in-process CDP bridge. The privileged application
window and personal Web tabs are never registered.

Diagnostic network URLs omit credentials, queries and fragments. Headers, cookies
and request/response bodies are not collected; page console text may still contain
whatever the site logs. Uploads use the normal sensitive-file guard, including
symlink targets. Downloads are saved as files, never automatically executed.

Electron receives upload bytes rather than arbitrary host paths and retains
browser downloads in its own temporary directory. The core persists bounded
completed download bytes under `browser/downloads/`, beside `browser/screenshots/`
in the session. This also supports an SSH core without confusing desktop and
remote file paths. A remote development server still needs a user-managed port
forward; the remote core cannot change the desktop's private-network policy.

Popups adopt Electron's existing WebContents so opener messaging and profile
cookies survive. Closing a page, a chat browser or the application releases its
views, debugger registrations, dialog waiters and transfer listeners.

## Verification

`make test` runs Go tests, type checks, build-helper tests and the renderer
Playwright suite. `make lint` runs the repository's Go and frontend lint gates.
The real Electron smoke uses a temporary profile, local fixture pages and mapped
test hostnames; it does not use an existing login profile or public websites:

```sh
cd desktop-app
pnpm test:browser
```

The optional live test additionally launches the built Go sidecar with isolated
data and sends a real browser task through the running LiteLLM proxy at
`http://localhost:4000/v1`. Build `core/bin/agent-host` first. It inherits
`LITELLM_MASTER_KEY` without printing it and uses `claude-haiku-4-5-20251001`:

```sh
cd core && go build -o bin/agent-host ./cmd/agent-host
cd ../desktop-app
PALADIN_BROWSER_LIVE_TEST=1 pnpm test:browser
```

The live check verifies actual iframe form state, uploaded content, persisted
download bytes, screenshot capture and diagnostics before accepting the model's
completion marker. The deterministic native smoke also checks tab/popup lifecycle,
profile isolation, foreign tab/download rejection, scrolling, drag/drop, prompt and
confirm responses, mobile metrics, handoff, annotations and network restrictions.

Native execution was verified on macOS; Linux and Windows were not run locally.
