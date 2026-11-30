## Problem and change

<!-- The concrete problem, and the structure or behavior that results. -->

## Evidence

<!-- Tests, builds and checks run (make lint, make hygiene, make test, focused specs),
     and anything not verified and why. A regression test for each bug fixed. -->

## Review checklist

- [ ] Behavior and wire contracts are preserved, or the change is called out here
- [ ] Failures are handled and carry context; no error is dropped without a stated reason
- [ ] Every goroutine, process, timer and subscription has an owner and a cleanup path
- [ ] External input is validated at the boundary it enters
- [ ] No secrets, credentials, build output or `tmp/` files are included
- [ ] Docs (README, PROTOCOL.md, ownership and IPC inventories, ADRs) match the change
