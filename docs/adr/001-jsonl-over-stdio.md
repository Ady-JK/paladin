# 001. Desktop and core talk JSONL over stdio

Status: accepted

## Context

The Electron app needs a long-lived Go process that streams turn events, answers
requests and survives renderer reloads. A local network server would expose a
port to every process on the machine and add authentication and lifecycle
questions. The same protocol must also work when the core runs on another host.

## Decision

`agent-host` reads one JSON request per line on stdin and writes one JSON
response or event per line on stdout. Diagnostics go to stderr, so stdout is
exclusively protocol. A remote core uses the same lines through `ssh -T`. The
wire is specified in `desktop-app/PROTOCOL.md`, and `methods.go` and that file
change together (a test fails when they disagree).

## Consequences

- No listening socket, so nothing to authenticate and nothing another local
  process can connect to.
- Anything printed to stdout corrupts the stream; code must use stderr or the
  logger.
- Ordering and backpressure are our responsibility: the dispatcher schedules
  requests per session and direct output applies backpressure when the
  renderer falls behind.
- A connection is one desktop to one core, not a shared multi-client server.
