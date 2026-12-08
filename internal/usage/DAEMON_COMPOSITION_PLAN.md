# Usage daemon composition handoff

This is a source-grounded plan for the daemon owner, not a daemon implementation or an independent certification of the authored usage packages. Production usage parent/HTTP files remain frozen after PHASE_FIVE.md's portable race gate. Source revision: 1f2ef5417569cd885d4768c34f10deca770c4b6d.

## Source and current host seams

Source boot/build.rs:164–198 reads settings key `usage` with startup-error propagation, defaults the whole incompatible value, starts one UsageEngine asynchronously, and separately loads/validates `application_telemetry`. The usage default is enabled=true, retention_days=180, metrics_interval_secs=60, clickhouse_path=None. Application telemetry and budget enforcement have their separate opt-in defaults; they must not be used to disable usage by default.

Source boot/tasks.rs:807–830 starts recorder/sampler/budget subscriptions regardless of immediate ClickHouse availability. The 120-second wait is an observational started/idle log, not an admission barrier. Source ottod/main.rs:521–555 starts the transcript tailer independently and selects isolated roots for E2E. Usage HTTP construction starts none of these tasks.

Current daemon/application.go creates one Store, auth cache/grants, bus, manager and feature services, but has no usage owner. Server.Run in daemon/server.go:95–118 refuses OTTO_MIGRATION_VALIDATION_ONLY before creating a lock/listener/state and again after resolving the owned profile. Preserve both refusals, the existing marker content/manifest and all migration inactivity. No new "adopt" switch or removal of a marker is part of usage composition. Direct application fixtures bypass Server.Run, so their fixture engine/home/watch/sampler options must be explicit and private.

## Concrete owner and construction order

A new daemon-only owner (suggested `usageRuntime`) holds the one *usage.Engine, *usage.Runtime, *budget.Service and http.Handler. It borrows Store, actual *sessionsrepo.Repo, *sessionmanager.Manager and *events.Bus. It must never close the Store or create a second journal/Engine for K8s, telemetry, admission, HTTP or sampling.

1. Obtain the canonical lifecycle-owned directory via ownedStateDirectory(ctx,store). Call usage.LoadHostConfig(ctx,settings.New(store)); propagate its error and unwind already-owned services. Do not use the HTTP best-effort loader for boot.
2. Call usage.StartEngine(ctx,cfg,dir,engineOptions) once. Default engineOptions use actual locate/OS starter; private daemon tests inject the real engine's private HTTP peer options or explicitly absent binary. Do not introduce an enabled=false production default or a fabricated readiness flag.
3. Call budget.New(store,engine). Preserve this same service for runtime ticks, HTTP and source feature admission. Config error, unavailable spend and measured exceeded are distinct results.
4. After the existing manager/bus are constructed, call usage.StartRuntime(ctx,usage.RuntimeOptions{Engine:engine,Sessions:sessionsrepo.New(store),Manager:manager,Events:bus,Budgets:budgets,Tailer:tailerOptions}). No WaitReady prerequisite. All constructor failure paths must close the newly owned Engine before Store teardown.
5. Construct usagehttp.New with that Engine, settings/sessions/workspaces repos from the same Store, actual manager, budgets, real auth resolver and usagehttp.NewPolicy(store,fullRequestGuard). Handler construction never activates runtime. Register/dispatch exact bindings below.
6. K8s and telemetry borrowers receive this actual Engine, not independent sinks or no-op callbacks. They must be stopped/joined before usageRuntime.Close. The telemetry collector is separately owned; an incomplete collector must not be advertised as active.

Frozen APIs are in OWNED_API.md. Runtime.Close() delegates to Engine.Close(); Engine.Close fences starts, joins runtime and tailer, performs final durable/legacy/metrics delivery, then closes sidecar/journal. Reinit retains the existing tailer/checkpoint. Use sync.Once in the daemon owner so failure unwinds and normal close cannot double-own lifetime. Keep manager/event bus/Store alive through usage close. Stop new external HTTP and other producer/borrower work first; preserve existing session shutdown/observer joins, then close usage while bus/store remain valid, then close bus/socket/auth/assets and finally Store. Do not infer that cancellation drains every unconsumed bus message; tests assert accepted events/checkpoints, not invented bus-drain semantics.

## Transcript environment and activation

Production TailerOptions.Home uses the daemon's explicit selected Home (source falls back to dataDir only when home is unavailable). RootsEnv comes from the same source process/environment adapter already used by daemon.transcriptEnvironment. Normal mode also passes nonempty GROK_HOME and ANTIGRAVITY_DATA_DIR as optional native roots. Preserve symlink/.. path semantics; add no project-directory restriction.

For source E2E isolation, select transcript.IsolatedDir(ownedDir) as the tailer's home, RootsEnv.Isolated=true, and omit native Grok/AGY overrides so no developer home is scanned. An explicitly configured OTTO_TRANSCRIPT_ROOTS remains source precedence, not silently ignored. Private tests supply private explicit roots and WatchFactory/RuntimeClock/snapshot sampler when they are not coordinator native gates. Normal production uses actual native defaults, not otto_no_fsevents or usage_sampler_fixture.

Server.Run's pre-side-effect validation-only guard is the activation barrier for copied migration profiles. Do not autostart usage from an HTTP constructor/import, snapshot validation, a UI screenshot against copied state, or a generic background-task recovery hook that bypasses it.

## Global credential guard is mandatory

Reuse the one actual auth.Repo/daemon token cache. Bearer resolution must retain RealUser, EffectiveUser, managed session, MCP and share facts. Do not mint a new global token for usage and do not authenticate ingest via a user bearer token. The actual manager already mints per-session ingest tokens, injects OTTO_INGEST_BASE/SESSION_ID/INGEST_TOKEN into children and verifies them in constant time. IngestBase must be the bound loopback listener origin, including its allocated test port.

A callback that only invokes current policy.managedWrite is **not** a full usage RequestGuard: it omits source global MCP/share/credential-class checks. The daemon owner must compose the actual source guard before extraction/grants:

- MCPOnly reaches no usage route; use the existing source denial text. Share/OTP scope reaches no usage route, including same-session `/sessions/{id}/usage`; feature_guard.rs:488 explicitly excludes usage. Preserve OTP-specific refusal.
- Source feature_guard.rs:163 checks route_class before body extractors. policy.rs:1569 marks usage/config, usage/budgets write and usage/install Admin. Agent credentials therefore receive the source administration refusal before malformed JSON on these routes. Do not replace this with the later RootAuthority fallback or a blanket human-only restriction on ordinary usage reads.
- Real managed read-only governance follows the source route allow list/fail-closed row resolution. Existing managedWrite can supply its read-only check only after the earlier credential branches; it must not replace them.
- usagehttp.NewPolicy then checks the real Usage feature grants (Admin for config/install/budget PUT; View otherwise), stamps request authority and invokes the supplied guard. Explicit handler require_root gates still use RootAuthority after extraction on their source order. Direct identity IsRoot remains the scope/privacy/workspace-admin axis.

Standalone usagehttp fixtures exercise these layers separately; their permissive private host callback is not mounted authorization evidence. Add daemon-mounted tests for all branches above, especially agent Admin denial before JSON, share/MCP denial despite root identity, ordinary root reads retained, and read-only fail-closed behavior.

## Exact bindings

All paths are under /api/v1. Register HEAD for GET, preserve source Allow/405 and let the handler own extraction/HEAD body stripping. Avoid Gin's default unrelated NoMethod Allow=GET,HEAD response for POST/PUT paths by using the established family dispatcher pattern.

| Method | Path |
|---|---|
| GET/HEAD | /usage/status |
| GET/HEAD | /usage/summary |
| GET/HEAD | /usage/by-kind |
| GET/HEAD | /usage/report |
| GET/HEAD | /usage/metrics |
| GET/HEAD | /usage/attribution |
| GET/HEAD, PUT | /usage/budgets |
| PUT | /usage/config |
| POST | /usage/install |
| POST | /usage/forecast |
| POST | /usage/ccusage-check |
| GET/HEAD | /sessions/:id/usage |
| GET/HEAD | /workspaces/:wid/sessions/usage |
| POST | /ingest/usage |

Ingest is exempt from bearer/global feature middleware, but not host/CORS/network ownership. The handler extracts JSON first; valid missing/bad token or absent session returns204, invalid JSON retains415/400/422/413. It must never be wrapped by a family bearer resolver before extraction. Mount global/session/workspace paths early enough that existing session family dispatchers do not swallow the usage suffix. Preserve encoded-path extraction and add a mounted invalid UTF-8 parameter check; standalone behavior is not yet an exhaustive URI extractor proof.

HTTP config saves before reinit; corrupt stored reads use best-effort whole defaults only here. Install performs actual explicit install/adoption before persisting; never trigger it from startup. Budget GET preserves unreadable-config errors. Existing Engine caches and per-handler label/workspace caches remain attached to this owner; no process-global cache sharing across unrelated fixture Stores.

## Admission is feature-specific

The budget leaf's CheckBudget(ctx,workspace,provider) returns Verdict{Blocked,Exceeded,Reason}. An unavailable configured spend read is not a measured zero or exceeded=true. Config-unavailable fails closed. Enforcement-off/irrelevant cap does not manufacture a scan. Warning-only exceeded must remain allowed with its reason.

Source callsites are product_host.rs:479, swarm_host.rs:105, goal_loops.rs:88/237/424/481, modules/review/routes.rs:366 (shared wrapper used by review launch/retry), and workflow_engine/nodes/budget_gate.rs:23. The workflow gate maps Blocked to Upstream with the reason; review/goal/product/swarm adapters retain their own exact error/result contracts. Mission's budget_warn projection is informational (routes/mission.rs:436), not admission.

Do not install this as a global ordinary-session spawn hook. The source does not gate every ordinary session this way, and current sessionmanager.PreSpawnHook.provision deliberately logs and swallows errors: putting admission there would silently permit blocked work. Wire at the actual source feature callsites as those hosts are implemented; list unmounted hosts as remaining integration rather than claiming universal admission from a budget service constructor.

## Coordinator gates and UI evidence

Before production adoption, the daemon owner should add private mounted HTTP tests with actual auth/repositories/budget/engine peer; validation-marker refusal must produce no usage sidecar/journal/watch artifacts. Exercise bind conflict, startup setting failure, every failure unwind, canceled initialization, startup-unavailable recovery, reinit retaining one tailer, same manager ingest token on actual allocated listener, borrowed collector close before Engine, and Store-open-until-final-checkpoint ordering. Acceptance_gates owns the separate opt-in actual ClickHouse Runtime lifecycle test; root alone runs actual native/engine commands.

Preserved UI bindings are ui/src/lib/api/usage.svelte.ts and modules/usage/{UsagePage,OttoUsage,UsageReportView,AttributionDrilldown,CcusagePanel,CostForecastChip,ModelBreakdown}. No frontend endpoint renaming is needed. After actual mounting, preserve desktop-usage.spec.ts's real-daemon available/version/shape, warm<3s, all query paths, scoped/slim/full report equality, explicit forecast and live Report/Download HTML assertions. The suite's root must explicitly provide the existing binary in the isolated daemon; no silent missing-binary skip counts as proof.

Preserve desktop-usage-closure.spec.ts light/dark phone390×844 assertions: selectable/clickable/Space-activatable chart days, visible cost columns, no page horizontal overflow, SVG scale>=0.99, empty summary/report states and Budgets heading. Its existing mocked wire fixtures are UI closure evidence, not backend mount evidence. Capture both existing `test-results/usage-phone-light.png` and dark counterpart; add actual-mounted desktop light/dark loaded dashboard/report plus unavailable/error+Retry and granted nonroot own-scope screenshots. Do not run snapshots against the copied installed profile. Actual installer/crosscheck actions in screenshot flows require explicit coordinator fixtures, never real network/npx by a worker.

## Code-only composition checkpoint

The coordinator subsequently approved a new daemon/usage.go owner and private tests, while retaining application.go/server.go wiring ownership. The physical constructor is composeUsage(ctx,store,tokens,authRoutePolicy,manager,bus,usageHostOptions). usageHostOptions explicitly requires captured Home and bound-loopback APIOrigin and carries Roots/GrokHome/AGYData, actual EngineOptions and optional private WatchFactory/RuntimeClock/SamplerFactory. The constructor loads startup config, checks the existing validation-only marker before engine creation, builds the actual Engine/budget/runtime/HTTP chain, and unwinds owned resources on errors. It does not mount itself. dispatchUsage retains exact known paths and forwards method rejection to the feature handler; unknown paths go to the next handler.

usageRuntime.Close fences new HTTP requests, cancels accepted request contexts, joins those handlers, then closes the source runtime/Engine. Actual manager/bus/auth/Store remain borrowed. Admission while closing is an explicit503 lifecycle fence; ordinary feature domain errors retain their source mapping. Source marker refusal is checked both at the existing outer Server.Run boundary and this direct-constructor boundary.

The source global usage guards are now concretely supplied in usageRequestGuard, with MCP first, Admin credential class before body extraction, managed read-only governance, then OTP/share denial before feature grants. All workspace paths in this exact family are sessions/*, allowed by source scratch guard. Do not run current daemon scratchPathAllowed's narrower literal sessions check over this suffix: the source routes/mod.rs permits starts_with("sessions/"). No unrelated feature helper was edited.

Undefined constructor/owner/dispatcher RED: /tmp/otto-daemon-usage-red.log. Initial actual gate exposed shutdown status502 versus lifecycle fence503; corrected without altering feature domain error mappings. An intermediate daemon build was blocked by another owner's staged accesshttp methods; /tmp/otto-daemon-usage-green.log preserves that output, with no cache workaround. Final isolated command:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/daemon -run '^TestUsageHost' -count=1
```

/tmp/otto-daemon-usage-final.log: exit0, daemon3.499s. Seven tests verify actual Store/auth/grants/session manager/events, explicitly absent fixture binary and private roots/watch/clock, default enabled=true without fabricated available status, source guard order, strict startup error and validation-marker refusal before lookup/watch/journal activation, required captured facts/canceled boot, nonroot granted privacy/scope, real manager minted token ingestion despite invalid user bearer and exact delivered event, and private HTTP cancellation/response joining before owned process stop. The Store and manager remain usable after close. No test uses actual native sampling/watch, installed CLI, real ClickHouse, downloads, or user profile. No application/server mounting or UI rerun is implied; independent review/root wiring remains next.

Lifecycle review follow-up: canceling an admitted request context alone did not release a stalled JSON Body.Read. TestUsageHostCloseInterruptsAndJoinsStalledJSONBody reproduced the hang; its RED manually released only the private body for cleanup. A nil parent also panicked in database/sql before WithCancel and held the DB cleanup mutex. The owned test binary was terminated with SIGQUIT after55.983s to retain a diagnostic stack; /tmp/otto-daemon-usage-body-red.log records both failures. No unrelated process or cache was changed.

The narrow correction rejects nil parent before DB access and canceled lifetimes before admission. After admission, lifetime cancellation now sets the original ResponseController read deadline, closes the accepted request body, and joins that callback before releasing the request WaitGroup. Normal authentication rejection stops the callback without reading/closing the body; already-closed admission installs no callback. TestUsageHostShutdownJoinsBodyCloseCallback verifies deadline-before-close and a deliberately delayed Close callback, not merely a canceled context. TestUsageHostCanceledLifetimeRejectsWithoutTouchingBody had its own semantic RED (/tmp/otto-daemon-usage-admission-red.log); the callback RED is /tmp/otto-daemon-usage-body-join-red.log. The writer probe observes WriteString as well as Write because io.WriteString otherwise bypasses an embedded recorder's Write override; that instrumentation correction did not change production assertions.

Final focused replay after these corrections:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/daemon -run '^TestUsageHost' -count=1 -timeout=60s
```

/tmp/otto-daemon-usage-body-final.log: exit0, daemon4.334s, all eleven private tests. Application/server wiring and actual native/ClickHouse execution remain outside this worker change. This supersedes the earlier seven-test3.499s checkpoint.
