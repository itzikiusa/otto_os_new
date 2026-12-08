# Agent-run managed host checkpoint

The source inventory is pinned to `1f2ef5417569cd885d4768c34f10deca770c4b6d`:
16 Rust files,7373 lines,95 test functions and372 source lines containing assertion
macros. `testdata/source-inventory.json` preserves file bytes/hashes, every title
and assertion line. Go reference groups are candidates for review, not an
assertion-equivalence certificate. Every source assertion remains pending review.
The immutable repository baseline ledger and source delta manifests are untouched.

## Physical host and boundaries

`NewService(*sessionmanager.Manager)` exposes `RunSessionTurn`,
`RunSessionTurnWith` and `RunAgentTurn`. Requests use actual workspace/user types,
real manager create/resume/PTY submission, authoritative persisted ownership,
per-session admission, manager turn holds and actual user-message activity calls.
The service has no canned reply, provider fallback, Rust daemon proxy, commercial
CLI dependency or success-producing host callback. Its private tests configure
explicit fixture executables through the real provider registry.

Each plain-chat turn owns a separate reply artifact directory and strict complete
nonblank JSON reply protocol where source permission policy allows. Claude/Codex
native final text remains a source-compatible fallback. Incremental transcript
baselines precede submission, including identical repeated prompts and fast native
replies completed before prompt confirmation. Silence never completes a turn.
Strict engine artifacts do not fall back to unvalidated native text after grace.

Cancellation spans lease admission, startup, submission and observation. Explicit
manual Stop joins startup before return; absolute deadline and assist future
abandonment return independently while Service.Close retains and joins ownership.
Cleanup retains the lease: a canceled queued waiter cannot
release or stop its predecessor. Created failed sessions retire when requested;
failed resumed sessions stay open. Manual owner cancellation kills a created session and
suspends a resumed one. Assist abandonment releases a borrowed resumed thread alive;
an assist cap explicitly kills a known borrowed thread. Success remains resumable. Result-watch recovery retains
final non-stop failures for inspection, kills prior attempts before retry, checks
supersession only before retries, and keeps an already-produced successful result
when a late stop arrives at the recovery boundary.

Source oracle bounds remain20s idle confirmation,90s missing handoff grace,
10s nudge,60s queue-only expiry and15min handoff/background-task linger. Pending
child completion is parent-notification evidence; child transcript movement is
progress, not proof of completion. Background linger keys on pending IDs and
survives a user ping. Actual transcript/task mtimes and descendant CPU protect
quiet work; a TUI's own repaint CPU does not count as descendant progress.

The three new source-backed manager methods are isolated in
`internal/sessionmanager/agentrun_activity.go` and `agentrun_probe.go`:
`ActivityArtifact(ctx,id)`, `TreeActive(ctx,id)` and `SkipPermissions()`.
They reuse owned transcript roots/policy and preserve source recent Codex floor,
AGY newest db/pb selection, safe provider IDs and750ms descendant-only CPU sample
with a strict >30ms increase. Existing manager core files were not changed.

Typed assist/fanout/retry helpers preserve source staged errors, document claims,
900ms default live preview, stat gating, at-most-once apply, stopped-job no apply,
per-slot error/panic isolation, completion order, quorum, deterministic caller
fallback and bounded user/automatic retries. These control-flow adapters do not
replace the concrete managed host. Blocking filesystem/fold tasks are owned and
joined; their panics are re-raised in the caller.

## Observed verification

All commands use `GOMAXPROCS=2 dev/go test -p 2 -tags sqlite_fts5` with the listed
package/filter; race flags are stated explicitly. Missing-API REDs preceded the
initial source helper, oracle, manager seam, managed host, watcher/recovery,
phase/log, metadata/offload, fanout, retry and assist implementations.

- Result/reply/fence/stat source helpers: GREEN0.230s.
- Initial oracle source windows: GREEN0.234s.
- Genuine private PTY two-turn/session ownership/startup cancellation: GREEN6.205s.
- Controlled native JSONL fixture process, identical prior prompt/old reply and
  two actual submitted new turns on the same managed session: GREEN3.014s.
- Waiting/resumed edges driven by private shell/file barriers: GREEN4.522s.
- A complete artifact accepted after owner cancellation reproduced semantic
  RED1.725s; cancellation before completion polling fixed it, GREEN1.814s.
- Default partial file/last-chance result, lease cleanup/pruning and canceled
  resumed startup: GREEN1.809s.
- Actual private PTY root CPU ignored and real descendant CPU recognized:
  GREEN2.090s.
- Combined race gate, no overlays/exclusions:
  `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/agentrun ./internal/sessionmanager`
  passed agentrun25.747s and sessionmanager31.490s. This checkpoint preceded the
  additional test-only source branch assertions and the cutoff correction below.

Self-review caught an artificial Codex cutoff clamp at the Unix epoch. The source
supports valid pre-epoch creation timestamps. A private pre-epoch file regression
failed0.280s; the clamp was removed from the new manager file and focused manager
agentrun race verification passed3.697s. The source baseline and its assertions were
unchanged.


Additional exact source reconciliation gates (no overlays or exclusions):

- Exact fanout/retry source control states: race GREEN1.441s.
- Real managed reply/chat option constructors: missing-API RED, then race
  GREEN1.429s. These constructors are consumed by the actual service and strict
  completion gate; they are not unused test helpers.
- Original incremental Claude/Codex scan/chunk fixtures, parent notifications,
  queue wake behavior and source prompt boundaries: race GREEN1.449s. Initial
  test failures exposed Go's default HTML escaping in fixture JSON, which differs
  from the source fixture serializer; only the fixture serializer was corrected.
- Exact child-null-stop/memo-cache/bash-set/TaskStop/Codex replay: race GREEN1.447s.
- Exact clock-ping/attachment/child-mtime/progress/lease edges: race GREEN1.487s.
- Actual live and persisted owner checks, absent-binding fresh private PTY
  fallback, and injected/account transcript roots: race GREEN4.867s.
- Strengthened created/resumed/queued startup and cleanup ownership assertions,
  plus exact two-child handoff fixture: race GREEN13.522s.
- Latest combined gate:
  `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/agentrun ./internal/sessionmanager`
  passed **agentrun30.028s** and **sessionmanager33.251s**. This includes every
  authored exact fixture and the source-backed pre-epoch correction.

Independent review reproduced two lifecycle defects with new private barriers:

- With a40ms injected absolute deadline and a private `PreSpawnHook` that ignores
  context until released, both create/resume exceeded250ms before returning.
  An assist runner that ignored context until its exact session was killed also
  blocked deadline and caller cancellation before the old post-join kill.
  These four semantic failures were observed together as RED3.218s.
- The source independently selects `TURN_TIMEOUT`; only explicit manual Stop
  drains startup. The Go service now selects its absolute deadline independently,
  retaining startup/cleanup ownership and its admission reservation in a tracked
  worker, copying values that outlive the returned deadline and fencing late
  `OnReady`. Explicit cancellation still joins. Source resumed absolute-timeout
  behavior is retained: it releases its thread rather than retiring it; late
  created sessions are retired.
- Assist stops preview polling and requests cancellation plus exactly one known
  session kill before joining the blocked turn. A late ready identity sees the
  abort fence and is killed. Document claim Stop remains wait-without-kill. The
  original source-shaped Hang fixture now ignores context and unblocks only on
  owned kill; all original assertions remain unchanged. Additional regressions
  verify exact session ID, producer join, zero parse/apply and no later preview.
- Focused corrected review regressions passed race3.426s. The required adjacent
  `Service.Close(ctx)` had missing-API RED then all review groups passed race5.327s:
  Close fences new turns, joins retained ownership workers, reports a timed join
  as an error, and lets subsequent Close finish after a held hook releases. It
  does not manufacture cancellation of active user turns; the host cancels its
  admitted work first. Actual private fixtures now close the service before
  manager/store teardown.
- Original source assist assertions with the noncooperative fixture passed
  race2.092s. Latest combined no-overlay gate after all fixes:
  `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/agentrun ./internal/sessionmanager`
  passed **agentrun33.352s**, **sessionmanager33.358s**. Independent recheck is
  pending; these author observations do not certify all95 source cases.

Production is frozen for independent review. No source assertion, frozen source
inventory or global ledger entry was weakened or certified by this authoring step.

## Remaining gates

The authored reconciliation is now 95 original source cases and 372 assertion
macros (370 directly inside cases and 2 shared fixture helper assertions). Every
source assertion retains its full expression, SHA-256 and source line, with exact
Go condition/file/line/hash references in `testdata/source-assertion-map.json`.
Both zero-macro source cases also have explicit Go assertion references. The map
reports 372 authored mappings and zero missing rows; every mapping remains
`author-mapped-awaiting-review`, and independent lifecycle/source review is pending.
The 79 Go test function declarations include a child-process fixture entry point;
function counts do not certify source behavior. Table/combined Go conditions can
cover multiple independently retained source assertions; their rationales explain
that correspondence. Group references never satisfy a source assertion row. Missing telemetry
composition also remains explicit: the source offload span `server.blocking` has
an authored owner-tested leaf but no actual offload context binding or collector sink composition yet. The scheduler/I/O behavior is implemented;
that instrumentation is not falsely marked wired.

DB assist consumption, context/skills composition, provider resolution, activity
storage and HTTP authorization need their separate integration gates. The parent
owns daemon composition, UI/E2E, commercial provider compatibility, application
build/performance and final ledger certification. No native desktop, ClickHouse,
commercial agent, real user profile, cloud endpoint or source build was executed
for this checkpoint. No whole-feature/build/throughput claim follows from scoped
private fixtures.

## Source abandonment distinction: stronger private lifecycle proof

Independent review required actual `Manager.IsLive` rather than merely a
non-exited database row. Stronger regressions observed RED9.633s: an expired
startup context could roll back a resumed thread, assist abandonment suspended a
borrowed thread, and capped known-session kill raced that suspension. The exact
source startup task now receives an uncancelled ownership context while its
observer remains cancellable; no late OnReady crosses the observer fence.

`RunAgentTurn` uses the source assist dropped-future path: abandonment returns
independently and releases borrowed resumed ownership alive. Explicit assist cap
kills a known session before joining. Public manual `RunSessionTurn` retains its
joined Stop and resumed suspension behavior. A cap before OnReady returns bounded,
with retained startup workers joined by `Service.Close`; unpublished created
sessions retire and unpublished borrowed resumed sessions remain live. Preview
pollers stop before return and no parse/apply follows cancellation.

All strengthened review regressions passed race10.455s. Latest complete scoped
no-overlay command `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/agentrun ./internal/sessionmanager` passed agentrun38.940s and
sessionmanager32.863s. The map retains all95/372 original rows and now adds five
explicit lifecycle regressions; every authored mapping awaits independent review.
These observations do not close telemetry instrumentation or certify the global
ledger. Production is stable for the independent recheck.

## Additive source polling flag recovery seam

Product's concrete host requires the source optional AtomicBool cancellation
parameter in addition to `give_up`. `RunWithRecoveryFlag` now owns that same loop;
`RunWithRecovery` delegates a nil flag. Checks occur before an attempt, after the
source unconditional flag-only retry backoff and after a final failed attempt.
A successful result survives a late flag. Setting the polling flag does not
cancel the attempt context or turn Stop into Superseded. Existing API behavior
and original source assertion fixtures remain unchanged.

Six additive pure boundary/delegation tests observed missing-API RED and race
GREEN 1.455 s (`docs/progress/reports/product-host-recovery-flag-*.log`). They
create no sessions/processes; actual provider retirement remains root-owned
verification. This addition does not certify the whole agent-run subsystem.

## Additive source fanout cancellation seam

`RunFanoutUntil` shares the existing runner with `RunFanout` (nil predicate).
The independent source flag is evaluated exactly once after every reviewer and
state callback settles, before summary or fallback. It does not cancel reviewer
contexts, and a late flag does not discard an already completed summary. Three
new boundary groups and all original source fanout fixtures passed race 1.441 s
(`docs/progress/reports/product-plan-fanout-promoted-private-race.log`). Original
assertion fixtures are unchanged. This does not certify all agent-run consumers.
