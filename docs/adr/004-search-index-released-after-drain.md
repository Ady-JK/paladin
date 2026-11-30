# 004. The search index is closed only after the request drain

Status: accepted

## Context

Session search keeps a full-text index open for the life of the host. Shutdown
first stops turns, then drains requests the host already admitted, and each wait
can time out. Closing the index when turns stop would turn a still-running
search into the slower scan fallback; never closing it left no owner for the
database handle.

## Decision

`ShutdownTurns` leaves the index open. After host EOF the dispatcher reports
whether every admitted request finished within its grace, and only then does
`main` call `ReleaseSessionIndex`. After a timed-out drain nothing is closed and
process exit releases the pool. The signal path exits directly after turn
shutdown. Grace periods and ordering are unchanged.

## Consequences

- A stuck request can keep the index open until the process exits, which is
  accepted: the alternative either changes what running searches return or adds
  a new wait to shutdown.
- Closing is idempotent, and searches after release fall back to scanning.
- Details and tests: `docs/RESOURCE-LIFETIMES.md` and `docs/REFACTORING.md`.
