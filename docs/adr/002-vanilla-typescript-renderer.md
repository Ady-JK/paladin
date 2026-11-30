# 002. The renderer is vanilla TypeScript with one API seam

Status: accepted

## Context

The renderer paints streaming chat, an editor, terminals and browser panes. It
needs fine control over what repaints, and it runs with no Node access behind a
narrow preload bridge.

## Decision

The renderer is hand-written TypeScript and DOM with no UI framework or router;
screens are elements toggled with `hidden`. Shared mutable state lives in one
`state` object. Only `src/core/api.ts` calls `window.paladin.invoke`; feature
modules go through it, so the renderer's whole view of the host is one file.
Streaming paints are coalesced and only the changing tail is rewritten.

## Consequences

- No framework upgrade path or component model; conventions replace them
  (single state object, feature modules with one concern each).
- The bridge surface is small and reviewable, and the e2e suite can replace it
  with a stub (`paladin-stub.js`).
- Strictness tooling (strict TypeScript, ESLint, knip) carries the discipline a
  framework would otherwise impose. New code must follow the existing patterns
  rather than introduce a second one.
