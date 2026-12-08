# Workflows Phase 2 review checkpoint

This is the approved bounded SQLite and pure-driver slice. It executes five actual kinds: `manual_trigger`, `transform`, `condition`, `loop`, and `log`. Other kinds return explicit unsupported errors. No daemon route, HTTP handler, scheduler, provider CLI, Git operation, remote request or user-profile process was started or registered by this work.

## Verification

```
GOMAXPROCS=2 dev/go test -p 2 -race -json ./internal/workflows ./internal/expr ./internal/cadence -count=1
```

Final retained output: `testdata/phase2-final-race.jsonl`, exit 0. Actual package times: workflows **8.902 s**, expr **1.305 s**, cadence **1.403 s**. There are 803 passing test events including subtests. These are scoped package race-test times, not an application build or resource benchmark.

`testdata/phase2-coverage.json` pins current Go bytes, shared chrono parser bytes, immutable inventory input and retained evidence. All 389 inventoried source cases (297 Rust and 92 TypeScript) and 1,268 assertion sites remain pending exact assertion mapping. Ninety-five have related grouped implementation/test links; those links do not mark complete source tests. The original inventory input remains unchanged.

The actual DTO oracle has **702** retained raw plain/path-aware/from-value cases. `state-oracle-output.jsonl` SHA256 is `2946ba6b4c01ed120362b683cedd4dd52689f3215b54d7980da790b6c5452e47`. Its harness contains the byte-identical complete 19,925-byte source core workflow types file, pinned in `state-oracle-provenance.json`; the coordinator built and captured it in the existing shared oracle target. The retained initial differential had 52 diagnostic-text failures and 650 matches; adoption of the shared `chronotime.ParseSerdeDateTime` seam fixed those 52. Final comparison checks acceptance, serialized values, diagnostic category/text/path/line/column. This corpus is not an exhaustive proof of every possible DTO input.

The existing 133 expression and 587 cadence source operations, exact complete catalog/template wire comparisons, and Phase 1 grouped tests also pass in the final command.

## Frozen construction and ownership

- `NewStore(*state.Store) *Store`, `NewTriggersStore(*state.Store) *TriggersStore`, `NewProgressStore(*state.Store) *ProgressStore` borrow the migrated application database. They do not migrate a separate schema or close the database.
- `NewService(ServiceOptions) (*Service,error)` requires Store, Triggers, Progress, actual Workspaces repo, BudgetChecker, actual Events bus, DataDir and Lifecycle. The three stores must share a database. Typed-nil budget dependencies are rejected. `BudgetChecker.CheckBudget(context.Context,workspace,provider) budget.Verdict` is directly satisfied by the actual usage budget service; its blocked/exceeded/unavailable distinctions are preserved. Pure kinds do not consult spend in the source. The separate `budget_gate` adapter remains unsupported.
- `MaxParallelRuns < 1` selects the source default of two. Composition passes overrides; construction does not reread global environment. There are fixed run workers plus one owned cancel-notification reader, rather than one waiting goroutine per queued row.
- `Start`, `RetryNode`, `Cancel`, `RequestSkipCurrent`, `Recover`, `ResumeQueued` and `Close` have typed operations. Admission uses request context and shutdown cancellation. After durable admission, execution uses the service lifecycle and survives the request ending. Close fences new admission, cancels and joins admitted operations/run workers/cancel reader, then releases in-memory queue identities; durable unfinished rows remain for reconciliation. It does not close borrowed DB/bus/budget/workspace services. Composition must drain external request handlers before closing their borrowed dependencies.
- Queued work executes FIFO; cancellation through the actual Store also wakes active or queued ownership. A canceled waiter is removed immediately, allowing a fresh explicit retry behind the remaining queue. Notifications are bounded; lag causes persisted-status rechecks. No catalog placeholder is presented as a running host.

## Implemented behavior and source references

SQLite definitions/version snapshots publish atomically; label-only edits retain the version, while instructions/graph/restart changes create immutable history. Missing pinned versions fail closed. The source is `otto-state/src/workflows.rs:277` (create), `:387` (publish), `:434` (snapshot), `:553` (idle admission), `:1021` (pinned definition).

Run status writes use persisted lifecycle CAS, progress writes cannot resurrect a canceled row, and terminal writes clear scope/approval state. Approval binds the pending gate/revision and actual reviewed publication-preview SHA. Checkpoints persist before and after actual loop operations; authoritative successes are adopted without replay, selected retry resets are transactional, and checkpoint pages enforce generation. Source: `workflows.rs:191` (checkpoint), `:215` (retry), `:1088` (CAS), `:1187` (cancel), `:1334` (approval), `:1421` (progress).

The stores include queue/recovery scans, acting-user lookup, active/chat views, history pages/summaries, guarded deletion with scheduled-task pause/history, and conservative batched run pruning with proof/scheduled references. Pruning returns cleanup identities and deletes no filesystem paths. Source: `workflows.rs:453`, `:732`, `:820`, `:873`, `:980`, `:1261`, `:1490`.

Trigger updates retain server-owned last-run cursor, rearm changed schedules, preserve author ownership on enable-only edits, increment eligibility generation and reject stale atomic schedule claims. Cursor advancement and run insertion roll back together on actual SQLite failure. Source: `workflow_triggers.rs:171`, `:217`, `:283`.

Progress projections clip errors/activity, omit large output/log bodies, compute detail versions, memoize at most 32 recent runs and repair imported/raw rows without rewriting recovery JSON. Repair work admits at most two jobs and handles at most 200 missing checkpoint summaries per call. Detail/history/active lightweight reads avoid decoding unrelated large bodies. Source: `workflow_progress.rs:33`, `:134`, `:180`, `:250`, `:301`, `:392`, `:437`, `:486`.

Raw stored node/checkpoint reads use the shared typed visitor before ordinary Go decoding, retaining source early-type-error priority over later malformed JSON. Optional null output is None, rather than a satisfied upstream dependency. DTO source is `otto-core/src/workflows.rs`; exact source bytes and oracle evidence are retained.

The driver follows source graph order, scoped adoption, upstream poison, edge expressions, attempt policies, per-node persistence/events/files and terminal CAS. Loop outer/inner attempts have actual durable checkpoints and per-iteration handoff files. Adopted skipped nodes retain upstream failure, and published top-level/array repo references update only this run's file-backed registry. The source runtime is `otto-server/src/workflow_engine/run/{admission,state,schedule,finalize}.rs`, `workflow_engine/nodes/mod.rs`, `workflow_engine/nodes/loop_node.rs`, and `otto-workflows/src/checkpoint.rs`.

## Actual fixture boundaries and remaining work

Tests use private migrated SQLite files, real transactions/triggers, real event bus, actual budget service over isolated spend records, and private context directories. They verify concurrent idle admission, rollback of failed version publication/schedule claims, lifecycle CAS/cancel races, preview approval guards, generation/projection repair/memo, actual five-kind branches/loops/checkpoint adoption, files/events, disconnect survival, canceled FIFO waiters, shutdown during blocked admission/backoff, and manually seeded restart states with scope preservation/unknown-effect refusal. Published repo paths in metadata fixtures are strings only; no repository was resolved or modified.

Recovery currently exercises pure nodes and manually seeded interrupted rows. Managed-agent done-file adoption, actual daemon/process restart, provider/session recovery, Git isolation and external operation ownership await Phase 3. Ten-hour elapsed timeout and app-scale performance/resource behavior were not run. SQL timestamp-column parse error wording outside the DTO serde corpus is not claimed complete.

The 21 other catalog kinds, actual prepare-context/Jira/repo services, agents/providers/tools, proof/workgraph integration, channel result delivery, schedule/event/chat consumers, all HTTP/auth/body/path boundaries, daemon composition and UI assertions remain pending. Input requiring declared repos or Jira context explicitly errors when this limited driver lacks its real host. The service is an internal trusted-call boundary; future HTTP must preserve the source authorization, input/scope validation and workspace ownership checks. No full workflow feature parity is claimed.

Phase 3 requires coordinator review before adding actual Manager/AgentRuns/provider/skill/Git host dependencies or mounting anything. The original source inventory and phased plan remain under `docs/parity/workflows-source.json` and `docs/plans/workflows-port.md`.
