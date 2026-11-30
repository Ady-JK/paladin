# 003. The agent browser has no remote-debugging port

Status: accepted

## Context

The agent drives a local browser with Playwright. Opening Chromium's
`--remote-debugging-port` would let any local process control the app's windows,
including the privileged main window, and would bypass the egress rules.

## Decision

Playwright connects with `connectOverCDP(transport)` to `electron/cdpBridge.ts`,
which forwards Chrome DevTools Protocol messages to each registered
agent-browser page's `webContents.debugger` and answers browser-level calls
itself. Only registered agent-browser pages exist for it. The agent's network
goes through a per-session egress guard that checks every resolved address, and
each session has an empty in-memory profile.

## Consequences

- Never re-add `remote-debugging-port`. The isolated smoke (`pnpm test:browser`)
  checks the bridge, frames, transfers and network policy.
- The bridge must implement the browser-level CDP calls Playwright needs, so a
  Playwright upgrade can require bridge changes.
- Web tabs the user browses use a separate persistent partition and are not
  reachable by the agent browser.
