# Vault composition handoff

The daemon owner mounts the real engine/HTTP adapter through the tested `internal/daemon/vault.go` helper. This document records the exact integration plan; application/server mounting remains coordinator-owned and the larger source gates remain explicit.

## Concrete construction

Use the lifecycle-owned migrated `*state.Store`, the daemon owning context, a captured HOME and the resolved profile/log paths. No additional database or migration is required. Do not infer HOME from DataDir: source default vault registration creates `HOME/.otto/vault/<slug>`. Development and validation must supply a private HOME; never enumerate/register an original profile's vaults to validate composition.

```go
protected := secretpaths.NewProtectedSet(secretpaths.Env{
    Home: home, DataDir: dataDir, LogDir: logDir,
})
engine, err := vault.New(ctx, store, vault.Options{
    Home: &home, Policy: protected, Logger: logger,
})
if err != nil { return err }
handler, err := vault.NewHTTP(vault.HTTPOptions{
    Engine: engine,
    Resolve: resolve,
    Policy: vault.NewHTTPPolicy(store, requestGuard),
})
if err != nil { engine.Close(); return err }
```

`resolve` has type `func(*http.Request) (auth.Context,error)`. Reuse the actual feature resolver: cached resolved context or token authentication, MCP-only restriction, share/OTP scope refusal. `requestGuard` has type `vault.HTTPRequestGuard`, `func(*http.Request,auth.Context,string) error`; bridge the existing real `authRoutePolicy.managedWrite` guard as sibling feature adapters do. Do not inject an unconditional successful guard. The concrete Vault policy itself sets request credential agent/root-withheld flags, checks source Product view/edit grants and workspace viewer/editor roles. Search and OKF validation are read-shaped POSTs for the Product grant, while the existing source method-based managed-write restriction still applies.

`DisableWatch` defaults false: use native Darwin FSEvents when available and source polling fallback otherwise. Tests that do not verify native delivery explicitly set true. Construction alone neither registers a root nor scans arbitrary user directories. Existing records become active through real engine freshness/scan operations. Root boot behavior should match source boot rather than inventing a scan of HOME.

The engine borrows `store`; `engine.Store()` exposes its actual typed DAO and `Store.Pool()` returns that same borrowed state. No domain `events.Bus` is required: this source family exposes status/content/graph generations and owns filesystem notifications; do not manufacture WS events for it.

## Router ownership

Route the existing22 source path templates (26 explicit method bindings plus12 implicit HEAD bindings) in `http.go` to the concrete `http.Handler` under `/api/v1/workspaces/:ws/vault/vaults`. Preserve both the collection and nested paths, implicit GET/HEAD, strict trailing slash and method behavior. The handler owns exact source extraction/body limits/errors and `Allow` headers, including `PATCH,DELETE` at the individual vault route. Forward the unchanged URL; no `StripPrefix` or path cleaning.

The daemon's Gin `NoMethod`/SPA fallback must not swallow Vault method errors or convert unknown API paths into HTML. Either delegate matched Vault paths for all methods to the handler, or mount exact supported methods and add the corresponding source `Allow` handling to the daemon's method registry. Do not add a broad SPA-catching wildcard. Existing per-route authentication must not be duplicated with a different extraction order.

## Close ordering and rollback

1. Stop HTTP admission and drain admitted handlers, including authentication, workspace policy and request-body extraction.
2. Close any future Vault consumers that may still call engine APIs.
3. Call `engine.Close()`: closes task admission, cancels background scans, stops/joins native streams and waits for accepted operations. An admitted rename deliberately survives caller cancellation and is joined before this returns.
4. Only then close the borrowed `state.Store`.

On every later constructor failure, retire the already constructed engine before unwinding the store. Add one engine close to the application's existing close-once chain; do not close the borrowed store from Vault.

`http.Server.Close` after a drain deadline closes sockets but does not itself join handler goroutines. Engine admission begins inside engine methods; authentication/body extraction can precede it. Thus engine task joining alone is insufficient proof that handlers cannot access the store after application shutdown. The daemon owner must preserve/join request ownership on its forced-close path as part of mounting this IO-capable feature; the old foundation comment claiming handlers do not block on IO is stale.

## Composition acceptance fixtures

Use a private HOME/data/log directory and actual migrated store/auth users/grants/workspace roles. Verify HTTP register→write→search→graph→history→restore→unregister, preserved source files after unregister, binary asset/HEAD, cross-workspace global-library visibility with independent role gates, viewer/edit denial and read-only agent policy. Assert actual no-follow/protected-root errors using only owned fixtures. Exercise graceful close during an admitted rename and during delayed pre-engine policy/body work, then reopen the private store/profile. Native event delivery and canonical-path evidence below are separate from HTTP composition.

## Evidence and remaining gates

Coordinator native private FSEvents gate passed (package race1.816s), log `reports/local/vault-native-watcher.log`; native canonical/case-only rename/hardlink gate passed (package race2.253s), log `reports/local/vault-native-canonical.log`. Latest full focused family race passed Vault27.052s/secretpaths1.275s/mimeguess cached/SPA1.271s, including the normal source20k metadata/1k actual-file and5k revision-index gates. The tagged10k hot-path and50k revision scale tests and optimized-release50ms revision budget remain pending. Darwin CGO-disabled canonical casing fidelity, Linux native watcher and Linux-only invalid-UTF8 fixture execution remain explicitly unproven. No full-feature or universal confinement certification follows from these gates.

## Physical daemon helper

`composeVault(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options vaultBootOptions) (*vaultRuntime,error)` is available in `internal/daemon/vault.go`. `vaultBootOptions` contains captured `Home string`, `LogDir string`, `DisableWatch bool`, `Logger *slog.Logger`; Home is mandatory, and DataDir comes from the actual borrowed store's `PRAGMA database_list`, rather than a second caller-supplied profile. The root can capture its existing `BootOptions.Home()` once and pass the resolved value. The helper builds the explicit protected set and real token/managed-write policies above. `runtime.engine` is the concrete shared engine for later consumers; no new facade or opaque generic store is introduced.

`dispatchVault(next http.Handler,runtime *vaultRuntime) http.Handler` delegates all methods only for the22 exact source path templates, retaining source405/Allow behavior and forwarding all other paths unchanged. Wrap the root handler at the existing outer service-dispatch level so Gin does not preempt it. The root owns adding runtime Close to application rollback/normal teardown.

The wrapper admits before authentication and decoding, uses the original writer unchanged, joins request ownership through Close and calls engine.Close only after admitted handlers finish. Cancellation sets the actual transport read deadline through `http.ResponseController` best-effort, closes only an accepted request's body, and waits for its cancellation callback before the handler is released. Rejected bodies are neither read nor closed. The source engine's admitted-rename completion contract still controls rename cancellation.

Focused real private-store/token HTTP helper tests passed2.335s with race: full registration/write/search/graph/history/CAS restore/HEAD/unregister workflow, preserved bytes, cross-workspace global rows with independent membership gates, captured private HOME default path, protected HOME/profile refusal, exact method/fallthrough behavior, and shutdown while actual SQLite authentication or JSON body decoding is blocked. These are helper composition proofs; root application activation and native events are separate gates.
