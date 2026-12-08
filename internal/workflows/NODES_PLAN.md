# Next workflow nodes: delay, budget gate and human approval

Plan accepted by coordinator: keep the 31 HTTP handlers; add only these three
actual node kinds. No daemon/app/migration/dependency edits. Source remains read
only. Product publication preview is explicitly unavailable without its actual
owner, not a parsed/fabricated successful publication identity.

## Source and dependencies

- `otto-server/src/workflow_engine/nodes/mod.rs:76`: delay is params.ms as_u64,
  default0, cap10000; sleep then return original input and `waited Nms`.
- `nodes/budget_gate.rs`: optional nonblank provider retains its original string;
  otherwise resolved run default. workspace_id string override, including empty,
  otherwise run workspace. Actual budget checker blocked=>Upstream reason or
  `budget blocked`; exceeded/warn continues with exact output/log/reason.
  `run/admission.rs:487` resolves workspace/global defaults through actual enabled
  registry once per run, ignoring unavailable global preference. Provider resolver
  ownership is being coordinated; no copied resolver or hardcoded Claude stub.
- `nodes/human_approval.rs`: expose actual Product preview first (unavailable in
  this slice), subscribe before opening persisted gate, clear old decision and
  rev-bump, emit waiting immediately. Prompt default exact literal. timeout_s
  as_u64/default86400/min60. Decision event matches run+gate and non-waiting;
  safety re-read30s. Timeout checked before reading row. Missing row/error,
  rejected/null approver, canceled status and successful output/log remain distinct.
- `workflow_budget.rs`: active10h excludes approval park and FIFO permit
  reacquisition, resumes remaining consumption instead of resetting duration.
- `workflow_engine.rs:1268`: source releases the active semaphore at approval and
  reacquires FIFO before returning. Source skip never bypasses approval, including
  a loop parked inside one. Existing recovery reenters a real interrupted gate.
- `workflow_product_publish.rs:66`: preview exposure requires actual publication
  parser/identity. Any publication_preview presence is unavailable here until the
  actual Product adapter is separately reviewed.

Budget remains the actual supplied `*usage/budget.Service` behind the frozen
BudgetChecker service seam; budget_gate will refuse a substitute implementation.
An additive Providers `*providerresolve.Resolver` is needed only for implicit
provider selection; explicit params.provider bypasses that lookup. Root is
composing usage and owns actual engine/budget injection. Existing shared actual
Store/event bus/approval HTTP policy provides ordinary human decisions; no new
outward service, CLI or network is needed.

## Accepted scheduler evolution

One owned dispatcher drains durable/in-memory FIFO; queued rows have no driver
goroutine. Active count stays <=MaxParallelRuns. Each started run has one owned
driver; a parked approval retains its call stack/loop checkpoint and releases its
active permit. It enqueues a resume waiter at decision/timeout, behind earlier
queue entries, and resumes only after reacquiring. Canceled waiters remove their
queue entry atomically; cancellation after grant releases the actual held permit.
Close fences admission, cancels dispatcher/owned drivers and joins all before DB
close. Driver/parked counts scale with actual started/parked runs, **not a constant
goroutine bound**. Do not claim otherwise. No goroutine is created per queued row.

A typed optional Clock/Timer is approved for deterministic time tests; nil uses
actual time.NewTimer/time.Now. It exposes no HTTP timeout override and no generic
executor callback. Active accounting owns a cancellation-aware timer, wakes on
pause/resume rather than polling, and is joined with its driver. Human decisions
use one shared subscribed event watcher plus a30s safety timer per parked gate;
registration occurs before the persisted gate opens. Store writes remain actual
SQLite transactions and authority, events are wakeups only.

## Tests first and checkpoint

Stage meaningful missing API/runtime RED with private migrated SQLite and real
budget rules/access/state/bus. Assert unsigned delay parsing/clamp and real cancel;
under-budget/warn/block/unavailable with actual usage records/config and provider
selection/override; pending gate flags/revision/no auto success, actual approve/
reject CAS, cancel not decision, timeout via controlled typed clock, immediate
matching-event wake and no-event safety recheck, scope/human HTTP policy retained.

Scheduler tests must prove active bound, parked release, FIFO reacquire behind
queued work, canceled resume waiter removal, no queued driver, loop gate call-stack
continuation, Close cancel/join and same-private-state restart reentry. Time tests
must consume budget before and after approval and show parked/reacquire time is
excluded without resetting previous consumption. Preview requests fail explicitly.
Retain source case/assertion links as pending until exact mapped verification.

Allowed scoped commands: GOMAXPROCS=2 dev/go test -p2 [-race]
./internal/workflows ./internal/workflowhttp. No original daemon, provider/Git CLI,
network request or native application execution. Next nodes remain unsupported.
