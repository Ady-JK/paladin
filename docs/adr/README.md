# Architecture decision records

Short records of decisions that are not obvious from the code and that a change
could silently undo. Each states the context, the decision and what it costs.
Add one when a choice would otherwise be re-litigated; do not add one per
refactor. Number records in order and never rewrite a settled one: supersede it
with a new record and update its status.

| Record | Decision |
| --- | --- |
| [001](001-jsonl-over-stdio.md) | Desktop and core talk JSONL over stdio, not HTTP |
| [002](002-vanilla-typescript-renderer.md) | The renderer is vanilla TypeScript with one API seam |
| [003](003-agent-browser-cdp-bridge.md) | The agent browser has no remote-debugging port |
| [004](004-search-index-released-after-drain.md) | The search index is closed only after the request drain |
