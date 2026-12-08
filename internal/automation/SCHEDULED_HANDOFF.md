# Scheduled runtime handoff

The selected `ScheduledTasksRepo`, `sessionmanager.Manager`, shared `agentrun.Service`, provider resolver, workspace repository, trust store, events bus and `RunNotices` are required constructor dependencies. `NewScheduledService` starts no supervisor, recovery or process. It rejects a validation-only migration marker before any effects. `DataDir` must be the actual selected absolute profile directory. No default-profile discovery or copied-profile activation is added.

`SpawnRun(ctx, capturedTask, trigger)` claims the task before awaiting SQLite, admits a real versioned snapshot and registers cancellation before returning its running row. Accepted work belongs to service lifetime, independently of the request. Two default permits precede CWD provisioning. Queued work can be canceled without starting a process. `Close` fences admissions, cancels queued/running work and joins every admitted worker. Close this service before shared workflow/runner/manager/notices/bus/store resources. A worker panic releases claims while leaving its durable running row for explicit startup reap, matching the source spawned-task failure boundary.

`ReapInterrupted` is an explicit pre-serving operation. It fences concurrent admission, reaps non-workflow orphans without advancing schedules and reattaches valid persisted workflow children without re-insertion or replay. Invalid snapshots finish interrupted with delivery/settlement skipped. Constructors never recover automatically. `CancelRun` owns late-started session cleanup and actual transactional workflow cancellation; it does not invent a canceled child result.

Owner-bound agents use the existing actual manager/provider/trust path and `RunWithRecovery`/`WatchForResult`; ownerless Claude fallback requires the actual optional orchestrator. Configured skills require the actual resolver. The source watcher default still requires complete embedded JSON even in a Markdown report: ordinary prose alone is insufficient. The private fixture includes `Details: []`; production validation is unchanged. Successful inspectable sessions remain live; explicit stop kills them. Report paths are distinct per admitted run and pruning consults actual global remaining ownership.

Shell execution is real `/bin/sh -c`, process-group isolated, with both streams drained concurrently and bounded to 512 KiB each. The new `pty.RequireChildObserver`/`ObserveChildExitUnreaped` merely delegate the existing waitid WNOWAIT observer; no second C implementation or reap owner was introduced. Signals happen while the PID is reserved, before the sole `cmd.Wait`. CGO-disabled unsupported behavior is explicit. The 300-second timeout and source retry delays are retained. Shell validation has not been executed by this worker.

Workflow handoff delegates actual `workflows.InsertRun`, `CancelInTransaction`, selected-store `AnnounceCancel` and `Service.StartAdmitted`. Committed children retain creator, version, input and persisted scope. There is no synthetic pending-row success or global resume. Source two-second status polling remains; this is separate from the unimplemented sixty-second scheduler.

Optional actual `proof.Service` stores source report Log/Info evidence and recomputes the pack. It never invents passing commands/diffs. `AttachProof` without that dependency refuses before admission. `RunNotices` uses actual notifications and events, source entity streak keys, workflow approval cleanup and Goal Loop status notices. `StartListener` is explicit and opt-in; Close cancels/joins before the borrowed notifications/bus/store. Root should share one helper for a selected profile. Actual worktree provisioning and report delivery are now implemented. `ScheduledOptions.Delivery` borrows the concrete shared `reportdelivery.Service`; non-none destinations refuse before admission without it, and mixed Store identities refuse construction. Success persists delivered/delivery_error separately from execution status, skips unchanged reports, and notifies a delivery failure only when no body was delivered. Close scheduled work before shared delivery. See `../reportdelivery/HANDOFF.md` for credentials and transport wiring. Worktree source fallback/refusal/GC is covered by root actual two-Git-fixture PASS2.470s (`reports/local/scheduled-worktree-actual-private-git.log`).

## Observed focused evidence

Private no-process tests ran with:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/automation ./internal/cadence
```

PASS automation 14.186 s, cadence 1.389 s. Source service API RED preceded implementation. Recovery's initial pool-wait fixture held SQLite's native write lock on a two-connection writer pool; making that fixture use one connection correctly tests cancellable Go pool admission. The pre-PTY sentinel panic first terminated the test binary (RED 0.703 s); owned worker recovery/claim cleanup then passed (1.704 s). These are private SQLite/pure/admission tests, not process validation.

Five actual private process tests were staged and subsequently executed by root (never by this worker):

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,automation_runtime ./internal/automation -run '^TestScheduledRuntime' -v
```

They cover real fresh-agent report/manual cursor, stopping an already started agent, failed shell retaining both streams, shell timeout killing descendants, and draining multi-MiB dual pipes while bounding retained output. All HOME/PATH/TMPDIR, workspace, data, fixture executable and report locations are private. Failure diagnostics contain only bounded private fixture input. Root ran this command: PASS all five, package6.019s (`reports/local/automation-actual-private-runtime.log`), covering report1.75s, stop0.23s, failed-shell0.21s, descendant-join2.31s and dual-pipe0.02s. This is bounded actual process evidence; full application, scale, UI and complete Automation parity remain pending.

Current combined selected race gate passed automation19.894s, reportdelivery3.016s, channels1.341s, channelsrepo1.895s, channelmodel cached. Actual scheduled HTTP12 bindings and5HEAD are physical; canonical-case root regression passed1.708s. The neutral commandrun extraction now owns the shared raw process runner; root post-extraction process replay remains separate from the earlier five-process PASS.

Explicit `StartSupervisor(ctx)` now activates the source immediate/60-second scan; its Close stops/joins scans while already-published service work remains owned. `Tick(ctx)` shares manual claims, preserves source due/arm/creation rules, and leaves a running row/cursor unserved if stop wins committed admission. Four actual private SQLite/cadence tests passed2.828s after missingAPI RED, including real reader/writer pool waits. No root application activation is added.

Remaining work: real Goal Loop controller and roles/commands/budgets/human proof and15 Goal HTTP bindings, application activation/recovery/close wiring, UI flows, independent source assertion review and scale/idle gates. Full Automation parity is not claimed.

Source settlement failure controls now use actual private SQLite triggers: transient cursor retry, all five backoffs followed by the final post-hold attempt, and rejected full-summary writes falling back to a persisted minimal error. These three tests passed9.200s. Only the source test clock's hold is shortened to two seconds; the production hold remains60 seconds. No process or user state was exercised.
