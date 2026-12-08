# Usage store source inventory and implementation plan

Planning snapshot: source `1f2ef5417569cd885d4768c34f10deca770c4b6d`. Production ownership is `internal/usage/**` only. No new production code or Go tests were written before this plan. Existing `pricing/**` and `assets/server/config.xml` are preserved; pricing is already consumed by `transcript/hostfold`. `SOURCE_INVENTORY.json` records immutable source hashes and all93 source test names (80 embedded module tests,13 e2e tests), including10 existing pricing tests. Counts are inventory, not a passing-parity claim.

## Source model and scope

`clickhouse.rs` is authoritative: the current store owns ONE persistent `clickhouse server` bound to an allocated loopback HTTP port. The crate introduction still describes the superseded per-query `clickhouse local` design. The port is HTTP only; do not replace it with the general Database Explorer driver or proxy any Rust daemon. JSONEachRow wire bytes, ClickHouse settings/timeouts, query summaries and explicit leases are part of the contract. ch-go is already pinned for database/native consumers, but the usage source itself uses HTTP, including exporter endpoint leases; no additional native transport is required here.

UsageConfig defaults to enabled=true, retention180days, metrics interval60seconds. Invalid/missing config falls back to the ENTIRE source default rather than partially merging fields. Disabled means no server/recorder; install and ccusage invocation remain explicit opt-in actions. Budget enforcement lives in the server budget module and defaults off independently. Source summary may return its source empty unavailable shape, whereas raw sibling-store queries and budget spend reads fail closed; preserve method-specific semantics rather than one generic zero/error policy.

## Source module inventory

| Source module | Responsibility / implementation boundary |
| --- | --- |
| clickhouse.rs (1274lines/12tests) | Binary discovery, managed child/config/old-local adoption, ping/retry, foreground/background leases, HTTP Exec/Query/Insert/batch, stats, park/unpark, PID verification/reclaim, shutdown. |
| engine.rs (3310/17) | Async initialization/reinit/self-heal, schema/init/TTL/repartition/compaction, legacy writer and flush barriers, durable outbox delivery, metrics batch, idle stop/sampler gating, raw sibling-store methods, all aggregate/report/budget/session/forecast/status/install operations. |
| types.rs (556) | Exact event/config/report/status/tailer/ccusage/forecast DTOs, enum/default/nullable/skip rules, totals arithmetic. |
| schema.rs (239/3) | Legacy usage/system_metrics schemas, workref additive columns, partition/TTL/parts tuning, durable ReplacingMergeTree + usage_accounted view. |
| ingestion.rs (321/5) | Dedicated SQLite WAL/FULL journal, checkpoint flatten/inflate changed parts, outbox stable IDs,100000-event backpressure, atomic source advancement, ack/crash replay; corruption never resets. |
| tailer/driver.rs (2484/16) | Real session attribution, complete-line cursor windows, live roots/watch reconciliation, held Claude response/late correction, exact Codex identities/models/timestamps/deltas, transactional checkpoint+owed events, legacy adoption without purging/rebuilding. |
| tailer/driver/native.rs (622/5) | Bounded Grok/Antigravity monotonic baselines, aliases, revisions, source identity/dedup and eviction. |
| tailer/driver/native/agy.rs (426/2) | Read-only provider SQLite snapshots, DB/WAL fingerprints, incremental marks plus32 revisable rows, parse seeds. |
| pricing.rs (354/10) | Frozen2026-10-11 rate cards; existing Go pricing package reused. |
| metrics.rs (82) | Real CPU/RAM/load/process sampler, two-refresh CPU interval and active-session field; source sampler intentionally blocking/off request thread. |
| budget_dedup.rs (216/7) | Exceeded/recovered edge transitions and generation/config/day check stamps. |
| ccusage.rs (327/3) | Explicit npx discovery/argv/process deadline, daily model parser, exact per-model/day cross-check and untracked rows. |
| lib.rs + tailer.rs | Public exports and transcript parser aliases, not a second parser implementation. |

## Consumer and contract inventory

- K8s source `lib.rs` MonitorSink and server `modules/ctx_impls.rs:102`: Available, Exec, InsertNDJSON, QueryRows. K8s owns monitor schema/queries/fleet; usage owns the actual shared storage lifecycle. No cycle/import from usage to K8s.
- Telemetry collector shares ClickHouse handle, endpoint leases and server PID, with a dead-server healing signal. Its collector/schema/export code is separate scope; only real storage/lease API is provided here.
- Daemon boot reads settings.usage, starts the engine asynchronously, launches transcript tailer with actual sessions/state/root policy, and shuts down cleanly. Daemon monitor schedules sampling and budget checks; budget admission/alerts consume session totals and BudgetDedup. These composition files are not owned here.
- Transcript disk/live HTTP folds already use usage/pricing. Reuse existing transcript roots, Claude/Codex/AGY/Grok parsers, cursor/counter/seen/ResponseFolder and source JSON semantics; new usage tailer only orchestrates accounting/attribution/durability.
- Source server routes: ingest/usage, usage status/summary/by-kind/report/ccusage-check/metrics/config/install/budgets(GET+PUT)/attribution/forecast, sessions/{id}/usage and workspace session usage. API contract: Usage:View; root all vs non-root own exact session-ID scope/external exclusion, sensitive status redaction; explicit root config/install/metrics/check/budget writes. No HTTP router is silently added in this internal-only ownership slice. Root must assign eventual usagehttp/governance/enrichment wiring separately.

## Frozen first host-facing seam

Proposed `Engine` implements the confirmed structural K8s interface directly:

```go
Available() bool
Exec(context.Context, string) error
InsertNDJSON(context.Context, string, string) error
QueryRows(context.Context, string) ([]any, error)
```

Queries return strict shared-Serde parsed/UseNumber-compatible values, never fabricated rows. Offline raw calls return the source Upstream `usage engine offline`. Construction returns the engine promptly and initializes asynchronously, with WaitReady for bounded callers; schema success precedes Available=true. Context/config/data-directory/process/clock/HTTP seams are explicit and tests always choose disposable paths. A ClickHouse lease exposes only the current actual endpoint and idempotent Close; background keep-awake never wakes/stamps, background wake is explicit and never resets the idle clock. Root supplies the owned profile at eventual daemon composition.

## Execution phases and RED/GREEN gates

1. **DTO/schema/client foundation and real monitor sink.** Author exact-source tests first for config/DTO/SQL/settings, private HTTP Exec completion/error/truncated200, JSONEachRow/summary/batches, blank inserts, foreground/background lease admission and one-wake concurrency. Observe actual RED. Implement HTTP client and managed lifecycle with injected private process/ping peers; real binary discovery/spawn/reclaim/config/adoption remain fixture-only in worker tests. Schema-init/degraded status and raw Engine methods form the first usable K8s dependency, not a claim of full usage parity.
2. **Durable ingestion and engine lifecycle.** Dedicated usage-ingestion.sqlite3 with single SQLite connection, WAL/FULL; transactionally persist changed checkpoint parts plus original event IDs before advancing sources. Replay unchanged IDs into usage_events_durable; ack only after confirmed insert. Cover corruption, failed commit, every delivery/ack crash boundary,100000-row backpressure, no reset, close/reinit drains and cancellation. Port writer90s/2000batch/20000retained/30minmaxdefer/15sdrain and metrics300s/2000bounded buffering; parked background never wakes or stamps. Fake clock/private children prove lease-vs-park races and shutdown joining.
3. **Queries, reports, budgets and administration.** Exact source SQL/scope escaping/window clamps/order/row defaults, query budget and cache generation/5sTTL/day rollover, last-known parked budget behavior, summary single-scan reaggregation, report2scan shape/session1000cap, forecast attribution, retention/partition verified row-count swap and marker-guarded compaction,5min disk/status cache. Port ccusage planner/parser/diff and explicit private executable runner; never run real npx/install/download. Root separately executes real CH schema/SQL/perf fixtures and user-approved installer flow.
4. **Source tailer and host metrics.** Reuse transcript primitives; source8MiB complete-line windows,100kseen/20kCodex/4096recent/100knativecaps,15shold,2sdebounce,20spoll/600sreconcile/60sattributionTTL. Persist checkpoint with owed events, stop on corrupt state, retry without source advancement on commit failure. Fixtures cover restart/partial lines/large lines/unchanged scans/custom providers/subagents/exact Codex attribution/Grok revisions/AGY read-only SQLite32-row revision window. Real watcher adapter reuses existing fsevents dependency. Metrics platform sampler requires a narrow existing-native or new dependency decision from root; tests inject actual numeric sample snapshots rather than invent platform success.
5. **Full scoped validation and handoff.** Preserve every source test/vector/assertion in an explicit ledger; distinguish83 new obligations from10 existing pricing cases. Run bounded project-wrapper Go gates with private peers/SQLite only, then request root's13 real isolated ClickHouse e2e cases, cancellation/parking/load/process-memory measurements, installed lifecycle validation and final consumer compilation. Do not mark whole feature complete from the first sink slice.

## Safety and dependencies

- No manifest edits by worker. Existing sqlite3, strict serdejson/chronotime, fsevents, transcript/session/state/events and pricing reused; choose a metrics dependency only after root approval/official stable-pin verification if needed.
- No default access to installed data, existing sidecar PID, native CLI, Keychain, actual user transcripts or provider DBs during implementation/tests. Existing provider SQLite is read-only in production; fixtures use temporary DBs only.
- Sidecar cleanup/reclaim is confined to the caller-selected owned data directory, source PID+command identity checks, and owned spawned-child lifecycle; never a PID-only kill, blind release, broad process sweep, unrelated-directory deletion or source profile mutation.
- Source schema migrations/adoption/repartition/TTL are ported as explicit owned-store operations with original-row preservation/count verification. Worker never executes them on user data. Root owns actual native starts/downloads, full manifests/integration and telemetry collector expansion.
- If root wants independent helpers, disjoint possible files are DTO/schema/budget/ccusage pure leaves, query/report SQL, native tailer accounting, and metrics adapter. This worker does not spawn helpers; root coordinates ownership before edits.
