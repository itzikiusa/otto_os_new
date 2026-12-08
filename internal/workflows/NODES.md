# Eight-kind workflow checkpoint

The actual private SQLite/service/HTTP race gate passed with eight implemented
kinds: manual_trigger, transform, condition, loop, log, delay, budget_gate and
human_approval. The other 18 catalog kinds return explicit unsupported errors.
This is not certification of the complete source workflow family.

Command: `GOMAXPROCS=2 dev/go test -p 2 -race -json ./internal/workflows ./internal/workflowhttp ./internal/providerresolve -count=1`.
Exit 0: workflows 14.006 s, workflowhttp 7.184 s, providerresolve 1.552 s;
106 passing test events. Retained `testdata/nodes-race.jsonl` SHA256:
`dcd270f34300ca8d2602e2f2fec2b8d7b7e65e7dcab840ca2529ea20ab36fec2`.
`testdata/nodes-coverage.json` records full source/current implementation hashes.
Previous Phase2/Phase3 packets describe historical checkpoints, not current code hashes.
The original source inventory and its pending assertion statuses remain unchanged.

## Behavior and authority

Delay performs actual cancelable sleep, with source unsigned parsing and 10000 ms
cap. Actual short sleep/cancellation is exercised; long time windows use the typed
Clock seam. Budget gate requires the actual usage/budget.Service. Tests distinguish
under cap, warning, block and unavailable usage, reject an allow-all callback,
and exercise the real provider registry. Implicit default is selected once at run
start. The additive provider resolver ignores global settings read failure while
preserving a valid workspace default; existing ResolveOrFallback remains unchanged.
Explicit nonblank provider retains its original whitespace and bypasses resolution.
A regression first failed when a later workspace read discarded the cached provider;
the final gate includes its correction.

Human approval opens an actual persisted gate, clears a previous decision, emits
waiting immediately and requires an actual stored human decision. HTTP managed
credentials cannot approve it. Rejection, cancellation, timeout, missing state and
approval are distinct. Event wakeups are hints; actual SQLite remains authority,
with the source 30 s safety reread. Product publication_preview presence is explicitly
unavailable until the actual Product owner is connected, including JSON null.

One FIFO dispatcher enforces MaxParallelRuns for active work. Approval releases the
permit, preserves the loop stack, and reacquires behind earlier queued work.
Canceled resume waiters are removed. Queued rows own no driver goroutine; started
and parked runs each retain an owned driver plus active-budget monitor. Parked
resource use therefore grows with parked runs; it is not a constant goroutine bound.
Close fences admission, cancels and joins dispatcher/watchers/drivers. Tests cover
cap two with twelve admissions, FIFO reacquire, canceled waiter removal and closure.
Typed-clock tests consume budget before/after a 48-hour park and a two-hour permit
wait, excluding both waits without resetting consumed active time. They do not
measure ten hours of wall time.

Live recovery is verified by closing a parked Service and constructing/recovering a
new Service over the same private DB/files. It requires a fresh actual approval,
keeps the prefix file modification time and preserves the source resume-attempt
exception. This is service recovery, not daemon/process restart evidence.

## Integration boundary

ServiceOptions adds Providers *providerresolve.Resolver and Clock (nil uses real
time). Production should supply the resolver over the same registry used by the
session manager, and borrow the same actual usage budget service/engine. Required
stores, workspace repo, bus, lifecycle and owned data directory remain unchanged.
HTTP retains all 31 implemented bindings; generator and scheduled-task conversion
remain unclaimed. No daemon mount, automatic triggers, native Git execution,
provider CLI, outward network request or user profile was exercised by this gate.
Selected source assertion links are recorded as related pending mappings, not
exhaustive assertion parity. Composition prerequisites are in DAEMON_PLAN.md.
