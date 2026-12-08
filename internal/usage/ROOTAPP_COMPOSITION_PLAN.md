# Root application usage composition: patch plan only

This plan adds no application/server/command code. The usage module and eleven private lifecycle tests are frozen at /tmp/otto-daemon-usage-body-final.log (race4.334s). The coordinator owns the eventual root patch. Source revision and full behavior are in DAEMON_COMPOSITION_PLAN.md; that document also records the required source guard order and real-engine/native evidence boundaries.

## Minimal public adapter seam

Add exactly one optional field to daemon.BootOptions:

```go
type UsageAdapters struct {
    Engine         usage.EngineOptions
    WatchFactory   tailer.WatchFactory
    Clock          usage.RuntimeClock
    SamplerFactory func() (usage.RuntimeSampler, error)
}

// Nil selects the source's actual engine, native watcher and sampler defaults.
// Test callers explicitly supply private adapters; this carries no policy,
// repository, configuration, readiness, admission or activation override.
Usage *UsageAdapters
```

The field belongs to BootOptions; the type can live in daemon/usage.go. Do not export the internal usageHostOptions or expose its Home/APIOrigin as an alternate authority. All production Home, provider roots, Store, auth, policy, manager, bus and listener origin come from the existing captured application facts. No `DisableUsage`, synthetic available flag, fake engine interface, alternate auth resolver, global token or budget bypass is proposed.

Nil **must** retain source default config: enabled=true, retention180days, metrics60seconds and normal locate/native adapters. A nonnil pointer merely supplies the existing concrete EngineOptions and source Runtime adapter types. Tests populate the whole private adapter set rather than relying on nil fields to fall back to native behavior. A test helper must construct a new watcher per call, including when BootOptions are reused across Server restarts; do not share a preclosed WatchStream.

## Root application patch

1. Keep Server.Run's existing two validation-marker refusals before lock/listener/state or after canonical profile resolution. At direct newApplication entry, after ownedStateDirectory and before any new usage work, keep/add the same refusal so direct fixtures cannot activate a copied profile. composeUsage also independently refuses the marker before lookup/watch/journal creation.
2. Use current capturedHome (application.go captures options.Home once) and owned dir. Use transcriptEnvironment(options) once for the source RootsEnv. Its provider-environment injection is important: a private Home alone does not clear inherited CODEX_HOME/OTTO_TRANSCRIPT_ROOTS/GROK_HOME/ANTIGRAVITY_DATA_DIR. If RootsEnv.Isolated, use transcript.IsolatedDir(dir) as usage Home and omit native Grok/AGY overrides, matching ottod/main.rs521–555. Otherwise capture nonempty native overrides from the same ProviderHost.LookupEnv, falling back to process environment only for the normal uninjected host.
3. Convert options.Usage to internal usageHostOptions fields by value. A nil adapter pointer leaves EngineOptions, WatchFactory, Clock and SamplerFactory unset so actual source defaults apply. Home, roots and APIOrigin are still supplied independently by the root. APIOrigin is the actual options.apiOrigin written by Server.Run from its bound listener; no default17700/7700/guessed localhost is allowed. The existing manager must already use this same IngestBase.
4. Once actual manager, bus, auth Repo and authRoutePolicy exist, call composeUsage(ctx,store,tokens,policy,manager,bus,usageHostOptions). Reuse its engine and budgets for later borrowers/admission. Do not wait for availability before returning HTTP or starting the tailer; startup remains asynchronous. LoadHostConfig startup errors propagate. The source120second wait may be an owned observational log only, never a tailer/HTTP barrier.
5. Add application.usage *usageRuntime and preserve construction-failure unwind. Suggested base stop chain after manager/terminal exists: stop other previously owned producers/manager, then usage.Close while bus/Store remain alive. Every later K8s/telemetry borrower wrapper must close/join before delegating to usage close. Do not close the borrowed manager/Store/bus from usageRuntime. Log Close errors through the existing logger since application.Close is void.
6. Wrap exact dispatchUsage under the existing outer hostguard+CORS, before family prefix dispatchers can consume /sessions/:id/usage or /workspaces/:wid/sessions/usage. It claims only known paths, forwards405 to usagehttp, and leaves unknown paths to the next handler. Ingest must hit this dispatcher before any bearer middleware; actual manager token verification and JSON-first extraction remain in usagehttp. No Gin-wide default Allow value may replace the feature's actual method list.
7. Do not add ordinary session PreSpawnHook admission: that hook logs and swallows errors. Budget CheckBudget is wired only at the source review/product/swarm/goal-loop/workflow gate callsites as those hosts are implemented. Mission warnings remain informational. This app patch mounts/owns the budget service, not all future feature admissions.

## Concrete fixture inventory and patch list

Inventory command was rg over all Go source excluding vendored third_party, checking newApplication, daemon.New/NewWithOptions, BootOptions literals and fixtureBootOptions. The complete raw result is /tmp/otto-usage-app-entrypoints.txt. There are only two direct newApplication callsites: Server.Run and integrated(t).

| File / entrypoint | Required patch before mounting |
|---|---|
| internal/daemon/application.go | Root fields/type + concrete construction/dispatch/unwind/close chain above. |
| internal/daemon/integration_test.go:fixtureBootOptions,integrated | Keep fixtureBootOptions() provider facts unchanged per its owner. Add a private fixture binding in integrated(t): fresh Home before configure, preserve configure overrides, then bind explicit private Usage adapters from the final Home unless the test already supplied a complete private Usage pointer. Preserve the currently sealed Store helper. |
| internal/daemon/server_test.go:start | Replace successful New(cfg) boot with NewWithOptions(cfg,privateFixtureBootOptions(t)) (a new test-only helper that retains fixtureBootOptions() facts and binds fresh Home/Usage). This path actually reaches Run and otherwise uses production defaults. |
| internal/daemon/integration_test.go:TestRunInstallsOwnedServicesAndPersistsAfterRestart | Use the revised private helper; each boot gets a new WatchStream even when options are reused. |
| internal/daemon/plugins_test.go and log_guard_test.go direct NewWithOptions | Use privateFixtureBootOptions(t); both actually run a server. |
| internal/daemon/transcripts_integration_test.go direct fixtureBootOptions calls | No signature change is needed for partial-service tests that never boot the app; preserve their explicit provider/root environment tests and partial-construction assertions. Successful app tests already inherit integrated(t) privacy. |
| internal/daemon/server_test.go constructor-only, cancelled-before-run, bind-failure, profile-lock-conflict and validation-marker cases | Constructors/failing pre-application Run branches do not activate usage. For clarity use private options on any path that could reach successful composition; keep New no-side-effect assertions genuinely production New. Successful restart/start paths must go through private start helper. |
| internal/daemon/sql_worker_config_test.go and transfers_config_test.go | Constructor/config-validation only; no Run. Keep normal production-default/no-side-effect contracts rather than rewriting them as simulated app tests. |
| internal/daemon/fixture_pool_test.go | Preserve lazy immutable template, production state.Open for clones, per-clone DB/WAL, t.Cleanup App.Close before Store.Close and TestMain pool cleanup. Do not seed disabled usage into the immutable template or add usage artifacts to it. |
| internal/engineintegration/clickhouse_daemon_test.go:newDaemonInteropApp | Add explicit Usage pointer: empty PATH/private HOME is insufficient because the default usage locator also probes absolute installed paths. Its real database-viewer ClickHouse fixture remains separate; do not accidentally start a second usage server or count it as source engine evidence. |
| cmd/desktop/main.go actual native app probe path | Add a probe-buildtag adapter function: normal build returns nil; otto_desktop_probe build returns explicit private usage adapters. A fresh profile or private HOME alone cannot prevent /opt/homebrew/bin discovery. Root probe launcher must pass/validate private HOME, clear external provider-root overrides and preserve existing native assertions. |
| cmd/ottod/main.go normal production path | Keep source defaults (nil Usage). Helper/version/error tests dispatch before daemon boot and need no runtime injection. If an actual fixture binary is required for UI/native HTTP tests, use a separate reviewed buildtag factory, not a production environment switch that silently disables usage. |

### Private fixture adapter contents

- Engine.Locate is explicitly absent (returns empty/error) unless that specific coordinator test opts into an explicit existing binary/private protocol peer. It never searches installed locations, PATH or user HOME. Leave config enabled=true; offline availability is real source behavior, not a fabricated ready response.
- Engine.Installer uses an injected private declining or file-only fixture runner and private Home; Engine.CCUsage uses explicit no-NPX/private runner. This prevents a newly added install/crosscheck test from accidentally invoking a real shell, download or installed CLI.
- WatchFactory creates a new private joined WatchStream; source transcript roots are private. A source scanning/watching test may explicitly supply the real watcher over its owned paths, but only root runs native gates.
- Clock blocks until canceled for unrelated daemon fixtures. SamplerFactory is also explicit (private raw-reader sampler adapter or a clear fixture-unavailable error), so advancing a clock cannot accidentally construct a native sampler. The constructor/runtime are still real; no fabricated Engine rows/readiness are supplied. Tests that exercise sampling use existing injected raw snapshot formulas.
- Home and ProviderHost.LookupEnv resolve a private dictionary only. Unknown provider-root keys do not fall back to the developer environment. Feature-specific fixture configure callbacks may override Home; usage root selection must read the final captured value after those callbacks.

The sealed helper was recently changed by acceptance_gates: integrated(t) now calls featureFixtureStore(ctx,t.TempDir()), which clones a lazy testfixture.Pool and reopens through production state.Open. It still calls fixtureBootOptions() and registers App.Close before Store.Close. The owner explicitly prefers preserving this noarg provider-facts helper and adding private Usage/Home binding at integrated(t) and actual Server.Run helpers; do not undo pooling or place runtime/watcher state in the sealed template. Root is running the sealed-pool baseline and owns the timing checkpoint before any fixture edits. The original immutable-schema/checksum/privacy tests must remain.

## Native and UI entrypoint classification

Standalone nativeprobe, wailsprobe, nativebridge/hostops/panes/windows/rooms/bar probes construct their own isolated native providers, not daemon.Server; inventory found no daemon boot there. Desktop app unit tests use testDaemon, so they also do not discover usage. Actual application lifecycle/restore/roles probes build and launch cmd/desktop with otto_desktop_probe tags; these DO own a real daemon and require the explicit probe adapter seam above. `cmd/desktop` help/version/invalid-args/missing-assets tests exit before NewWithOptions and retain their no-profile-side-effect assertions.

ui/e2e/global-setup.ts currently launches the real ottod binary with OTTO_E2E=1 but inherits the host HOME/PATH after prepending fakeBin. Source isolated transcript routing prevents provider-home scans, but the default usage locator can still discover installed ClickHouse through well-known absolute paths. Before actual mounted UI tests, root must choose a reviewed explicit fixture executable seam: e.g. a test-buildtag command factory that supplies the single Usage pointer and an explicit existing official ClickHouse binary for the real usage suite, with private roots/CLI runners. Absent-binary fixtures must never silently count as desktop-usage.spec.ts engine proof. The production distribution binary retains nil adapters and actual source behavior; no generic disable flag is proposed. Existing acceptance.py's daemon-build stage builds the production binary, so a separate fixture binary stage/path is needed if adopting this option.

Do not count native provider tests run with usage fixture-offline adapters toward complete application resource or usage-engine fidelity. A future full production resource lane must run actual source-default usage against owned state and an explicit actual binary with privacy-safe roots, and account for its real child and sampler. Existing standalone native/ClickHouse proofs remain separate.

## Required staged checks before root wiring is accepted

1. Add mounted undefined/404 RED for known routes before the root patch; retain original handler/source regressions.
2. Add fixture-coverage assertions/counters: ordinary integrated and successful Server.Run fixtures use private locator/watch/clock/sampler/installer/NPX adapters, zero installed/native fallback. New/validation/bind/cancel refusals create no journal/sidecar/watch. Both cloned and fresh fixture paths remain private and independently owned.
3. Mounted actual auth matrix: MCP, Admin credentials before bad JSON, managed read-only failure, OTP/share, real grants/root privacy, wrong/right ingest token against bound origin, exact encoded id/wid path and HEAD/405 behavior. No auth injection in BootOptions. Include source-allowed scratch/sessions/usage; current unrelated scratchPathAllowed helper is narrower than the pinned source starts_with sessions/ condition and must not block this route.
4. Mounted HTTP stalled-body cancel/deadline/close/join and application shutdown: stop producers/borrowers, close usage while bus/Store live, then bus/auth/assets/Store. Constructor failure after usage creation must unwind it. Repeated options/restarts create fresh watcher ownership.
5. Run scoped root-owned daemon/command/engineinterop fixtures before any native/application or full suite. Then root runs the explicit actual-runtime strengthened-ID test, native app probes and UI assertions/screenshots. No worker executes actual engine/native/download commands as a shortcut.

This remains a plan; application.go/server.go/BootOptions/commands/helpers were not edited by this inventory.

## Sealed-helper owner confirmation

acceptance_gates confirmed the current API/ownership above and no additional reflink lease cleanup in integrated(t). Only its state.Open line changed. Use a test-only privateFixtureBootOptions(t) for successful Server.Run callers and keep fixtureBootOptions() unchanged for provider facts. In integrated(t), allocate the default private Home before invoking configure, preserve that callback's Home/provider overrides, then bind private Usage adapters after configure so their installer Home follows the final selected Home. Tests explicitly overriding Usage must provide their own complete private adapters; no production default is modified. Do not edit while root's baseline load is in progress.

## Approved adapter staging (2026-10-23)

The coordinator approved and the worker implemented only `BootOptions.Usage *UsageAdapters` in `application.go`, the new four-field public type, and explicit private fixture bindings. Application construction, route mounting, shutdown wiring and `server.go` remain coordinator-owned. The desktop `main.go` change is only the approved literal `Usage: desktopUsageAdapters(dataDir)`: ordinary builds return nil; `otto_desktop_probe` builds supply private locator/install/cross-check/watch/clock/sampler adapters. Probe launchers must still supply private HOME and transcript override environment, since these adapters do not replace root discovery or authorization.

`fixtureBootOptions()` and the sealed schema pool are unchanged. `integrated(t)` starts with a fresh owned Home, applies the caller's existing configuration callback, then binds Usage to the final Home unless explicitly supplied. Successful direct Run fixtures use `privateFixtureBootOptions(t)`; constructor, canceled/bind-failed and validation-marker refusal tests retain their original production-default assertions. The external ClickHouse interop helper supplies the same explicit private usage adapters while retaining its separate real DB fixture. No installed ClickHouse/installer/npx/native watcher/native sampler was executed by the worker.

The tests first failed at the undefined `privateFixtureBootOptions` and `BootOptions.Usage` APIs (`/tmp/otto-daemon-usage-adapters-red.log`). The private adapter/source-host race command `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/daemon -run '^TestUsage(Private|Production|Host)' -count=1 -timeout=60s` then passed in 4.549s (`/tmp/otto-daemon-usage-adapters-green.log`). This proves explicit declined native/installed adapter boundaries, fresh watcher ownership, final configured Home retention and the previously isolated usage-host assertions. It does not prove mounted daemon usage behavior.

Desktop informational/invalid-argument/missing-asset tests passed in ordinary and `otto_desktop_probe` builds (0.475s/0.471s). Both exit before constructing the native shell or daemon. Compiler warnings remain the existing deprecated AppKit menu API and duplicate `-lobjc`; no actual desktop probe was run.

The four affected successful Server.Run fixtures also passed a focused private race replay in 2.687s (`/tmp/otto-daemon-usage-private-run-fixtures.log`): actual HTTP cancellation/profile reopen, owned-service persistence/restart, plugin governance and selected log-directory filesystem protection. The external engineintegration helper compiled with its real-interoperability build tag but `-run '^$'` executed no tests (0.469s, `/tmp/otto-engineintegration-usage-adapters-compile.log`). Actual mounted Usage/real engine/native application verification remains a coordinator gate after composition.
