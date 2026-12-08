# Approved usage host/HTTP composition

Source inventory: otto-server/src/routes/usage.rs, policy.rs, monitor.rs, boot/build.rs and boot/tasks.rs; ottod/src/main.rs start_usage_tailer; current pinned revision1f2ef5417569cd885d4768c34f10deca770c4b6d. Existing Engine/tailer/sessionsrepo/settings/events/sessionmanager instances are reused. No new database, journal clone, Rust proxy or second ClickHouse owner is introduced.

## Lifetime and stable seams

1. `LoadHostConfig(ctx, *settings.SettingsRepo) (Config,error)` reads settings key usage. A startup DB error propagates as in boot/build.rs; missing/malformed/incomplete values use the existing whole-default ConfigFromJSON. Engine construction remains the existing StartEngine and is asynchronous.
2. `(e *Engine) StartTailer(ctx, *sessionsrepo.Repo, TailerOptions) (*tailer.Handle,error)`. TailerOptions carries explicit Home, RootsEnv, GrokHome/AGYData and optional fixture WatchFactory. DataDir is the engine's existing data directory; Sink is exactly e; Generation is sessionsrepo.AttributionGeneration. Starting a second owned tailer or starting during close fails. The tailer starts immediately, including when the engine is disabled/unavailable, preserving source checkpoint/retry behavior rather than waiting120seconds for ClickHouse. Engine.Close first cancels/joins this child (including native callbacks/final checkpoint) before final delivery and SQLite closure.
3. `StartRuntime(ctx, RuntimeOptions) (*Runtime,error)` requires the existing Engine, actual SessionsRepo, session manager and event bus plus explicit provider paths. It starts the owned tailer, one activity recorder and one persistent sampler. The sampler waits3seconds, checks actual LiveCount/Available/SamplerWanted, samples off request paths, stores the actual metric and publishes UsageMetricsTick; it re-reads exact interval seconds each loop. Provider-cache failures are not cached; removed/exited/archived events evict cache entries. Source lagged bus messages continue; closed bus stops. The budget tick joins the real budget leaf once available.
4. Runtime.Close cancels/joins recorder/sampler/budget loops, then closes the Engine and its tailer before releasing the backing store. K8s borrows this same Engine sink and must stop its collectors before runtime shutdown. No new background startup occurs through importing a package or constructing HTTP handlers.

Normal daemon boot must explicitly call StartRuntime, matching source autostart. Validation/copied migration profiles must not call it. The daemon owner retains the validation marker/activation check; this package will not discover/open an installed user profile, launch from a copied migration snapshot, or implicitly choose process home/environment during fixture setup. Production daemon composition explicitly passes source process roots; tests pass isolated homes/provider roots. The actual Darwin/Cgo watcher is the production default. Portable worker tests explicitly select otto_no_fsevents; the native leaf was separately coordinator-verified.

## HTTP ownership

New internal/usagehttp owns the exact14paths/15bindings:

- GET /usage/status, /usage/summary, /usage/by-kind, /usage/report, /usage/metrics, /usage/attribution, /usage/budgets.
- PUT /usage/config and /usage/budgets.
- POST /usage/install, /usage/forecast, /usage/ccusage-check.
- GET /sessions/{id}/usage and /workspaces/{wid}/sessions/usage.
- Exempt POST /ingest/usage.

All are under /api/v1. GET retains HEAD semantics; other methods retain405/Allow. The service receives the existing Engine, SettingsRepo, SessionsRepo, WorkspacesRepo, Manager and real budget service. Required auth resolver/host guard/policy/session-view gate are injected and fail closed when absent. A real shared-access adapter binds Usage feature capability and workspace roles; no allow-all default. Ingest instead requires the actual manager's VerifyIngestToken+Get and never uses user-bearer auth.

Policy before extractors: Usage:Admin for config/install and budget PUT; Usage:View for other governed paths, including budget GET and session/workspace usage. Explicit require_root follows source handler extraction order for metrics/config/install/budgets/attribution/forecast/ccusage-check. Direct user.IsRoot controls summary scope/status redaction/workspace admin selection; it is not replaced by RootAuthority. A valid ingest body is extracted before token verification, so invalid JSON/content type remains a framework error even when headers are absent; valid unauthorized/no-session ingest returns204.

JSON uses shared httpjson/serdejson schemas, preserving nullable/default/tuple/duplicate/UTF8/extraction order. Query integers and booleans match source serde_urlencoded diagnostics/defaults, followed by exact route-specific clamps. Source config PUT reads stored config with its documented best-effort load fallback, saves before reinit, then applies interval/TTL and returns actual status; install adopts the owned binary then persists its path. Source budgets config read failures remain errors, never editable empty defaults. No HTTP handler invokes a private engine double.

Caches stay scoped to the constructed handler/store, preserving source lifetime without sharing rows across unrelated profiles: usage labels TTL5seconds (error not cached), workspace session totals TTL60seconds per days (error not cached), existing engine totals TTL5seconds/generation/single-flight. Root summary runs label projection concurrently with engine queries. Others obtain owned IDs first and always exclude external sessions. Session enrichment uses ListUsageLabels and one workspace lookup per distinct needed workspace. By-kind is source best-effort; report/summary engine query failures retain errors. Session usage uses the existing transcript viewer gate; workspace usage applies viewer/admin/VisibleIDs before filtering the cached actual rollup.

## Test-first sequence

A. Parent composition undefined-API RED with private state.Store+actual SessionsRepo, isolated transcript trees, actual Engine/private HTTP fixture. Verify single sink/journal, startup before sink ready, disable/reinit/park handling, source attribution and checkpoints across process-lifetime restart, exactly-once original ID replay, duplicate-start refusal and joined shutdown. Optional coordinator gate uses the explicit existing ClickHouse binary with the same private fixture roots; worker never runs it.

B. Runtime recorder/sampler undefined-API RED with actual events.Bus and private sessions, injected snapshot sampler/clock. Verify provider cache eviction/retry, source trail filtering/token/cost/workrefs,3second initial tick, interest/idle checks, parked no-wake, exact interval updates, event emission and cancellation/join.

C. HTTP undefined-API RED covers every binding with real private repositories and Engine; exact source auth matrix, RootAuthority-vs-direct-root axes, label/session caches and row visibility, JSON/query/extractor ordering, config persistence/error ordering, install injected runner/no-overwrite warning, real budget leaf contracts and ingest token failures. Copy every original usage route assertion before adding edge cases.

D. Combined portable race gate through bounded dev/go -p2. Native FSEvents/sampler and real ClickHouse host composition run only by coordinator against private paths. Daemon mounting/background activation remains a separate reviewed composition patch owned by the daemon coordinator.

## Dependency requiring coordinator dispatch

The source full budget service (otto-server/src/budget/mod.rs plus core budget DTOs) is now present under disjoint ownership: internal/usage/budget/**, no import of parent usage. It consumes SettingsRepo and structural SessionTotalsForBudget/Background signatures using reportmodel.SessionTotals; exports exact config/status/verdict/admission behavior and source tests. Existing budgetdedup is reused by the runtime sampler. No placeholder budget success/empty status will be mounted while that service is absent.
