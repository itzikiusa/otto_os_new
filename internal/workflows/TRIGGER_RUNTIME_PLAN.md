# Actual workflow trigger runtime plan

The source runtime is `otto-workflows/src/triggers.rs::spawn_event_trigger_listener`,
`triggers/schedule.rs::tick`, and server `workflow_trigger_scheduler.rs` (immediate
pass, then one cancelable 60-second timer). Existing `TriggersStore.ClaimScheduledRun`
and `Store.AdmitRunIfIdle` are the actual transaction authority; `Service.StartAdmitted`
starts exactly their committed child. No callback executor, alternate DAO or second
workflow service is needed.

New `TriggerRuntime(parent, *Service, TriggerRuntimeOptions)` borrows that exact
service/store/triggers/workspaces/event bus and owns only schedule/event workers
and per-call admission. Construction does not fire anything; explicit `Start()`
subscribes synchronously and starts the two loops. Root must choose startup only
after copied-state/adoption/recovery gating. `Close()` cancels and joins its own
calls/workers before the borrowed workflow service, database, bus or providers close.
Direct `TickSchedules(ctx, chronoNow)` and `HandleEvent(ctx, events.Event)` drive
real admissions in private tests without wall-clock waits or synthetic run outcomes.

Schedule behavior: shared cadence effective cursor max(last_run,armed_at), creation
anchor, IANA timezone; deleted workflow/workspace skip; active run skips without
advancing cursor; actual claim CAS protects generation/cursor/overlap; source input
contains only schedule/prompt/nonblank four result destinations (no location copy).
Cancellation is checked before claim and again before actual StartAdmitted, keeping
a racing committed pending child durable rather than starting teardown side effects.

Event behavior: exactly ReviewChanged/BudgetExceeded/ProductChanged/SwarmStatus/
ImprovementRunFinished/InsightReady; the first five scope to their workspace,
InsightReady is global. Serialize the actual typed event once. Filter is flat
field-to-source-Value equality: nested objects compare structurally without numeric
kind coercion. Reuse the existing expr equal visitor through a narrow exported
wrapper; no duplicate JSON/parser/equality engine. Reuse actual atomic IfIdle,
source event input (kind/prompt/result destinations, no event payload injection).
Bus lag logs then continues, bus close/cancel exits, WorkflowRunUpdated never fires.

Tests first: exact source input assertions; request typed event mapping/filter cases;
real persisted once/interval cursor, active-run skip/cursor preservation, disabled/
retimed claim controls, concurrent event IfIdle, cross-workspace/global event scope,
actual manual→log and parked approval driver, close-cancel while writer pool blocked,
explicit Start→real bus delivery and immediate timer schedule, source60s fake-clock
supervision and prompt/exit ownership. Only private migrated SQLite/bus/budget rows;
no provider process, CLI, remote broker or copied profile.

Automatic startup/adoption/recovery/retention/orphan sweep and chat/result delivery
are distinct remaining runtime obligations and will not be counted by these loops.
