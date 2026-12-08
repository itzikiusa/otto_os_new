# K8s daemon helper composition proposal

The Kubernetes owner confirmed `internal/k8s/**` and `internal/k8shttp/**` frozen; its authoritative code-only plan is the final section of `docs/parity/kubernetes.md`. Root owns application.go/server.go, any BootOptions field, mounting and native/real-engine gates. This proposal creates no second Usage owner and does not activate copied state.

Proposed helper API (new `internal/daemon/k8s.go` only after root approval):

```
type k8sHostOptions struct {
    Home string
    Environment []string // nil: source inherited environment with captured HOME
    Executor k8s.Executor // nil: actual OS executor with that captured env
    Locator *k8s.ToolLocator // nil: source locator, Home captured
    Logger *slog.Logger
}
func composeK8s(parent context.Context, store *state.Store, tokens *auth.Repo,
    policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus,
    secretStore secrets.SecretStore, engine *usage.Engine,
    options k8sHostOptions) (*k8sRuntime,error)
func dispatchK8s(next http.Handler, owner *k8sRuntime) http.Handler
func (*k8sRuntime) Close() error
```

Require actual parent/store/policy/tokens/manager/bus/secrets/engine and captured Home, validate owned profile marker before any constructors. Borrow the exact `usageRuntime.engine` even if temporarily unavailable. Never create/reopen Usage or snapshot Available into a permanent nil sink. Reuse already selected BootOptions.Secrets; do not call ownedCredentials again. Environment is copied once; normal source uses awsSourceEnvironment(Home), explicit private fixtures supply a complete private slice, lookup derives from that slice. Preserve KUBECONFIG and AWS credentials in production without logging values.

Construct one ListCache, DashboardCache, CounterState and LatestSnapshots. Allocate an owned private temp directory for ProxyOptions, removed only after all owners join. Create ListGateways and PodHTTP with the same environment/lookup/Home. Create ClusterService with actual Store/secrets/events/profile, actual OS executor or explicit private executor/locator, real manager connection bridge, and real purge/forget callbacks. Manager bridge loads the actual workspace and calls Create with source provider/title/meta/command; it adds no invented permission gate or fake session. Purge attempts every source SQL while sink available and records failures best effort.

Create actual Collector, Dashboard and Fleet with the same borrowed engine. StartSupervisor against actual MonitorRepo and bus, source per-cluster monitor opt-in, with no schema/wake/readiness shortcut. Parent marker refusal is mandatory before this scheduler. Fresh fixtures have no enabled cluster rows; no user cluster/config is read or probed during constructor tests.

Build full resolver through actual tokens.Authenticate and k8shttp.NewPolicy(Store, policy.managedWrite). K8sHTTP itself owns MCP/share/admin/grant/resource/source authority order. New router receives all actual services; dispatch only k8shttp.Handles(EscapedPath), behind root host/CORS and ahead of SPA. Unknown routes retain fallback, known methods retain actual405/HEAD.

Admission owner mirrors the proven Usage pattern: fence accepted requests under mutex; attach lifetime cancellation; unblock accepted Body.Read through ResponseController read deadline plus original Body.Close; join the interrupt callback and accepted handlers. Close fences/cancels, joins Supervisor, drains accepted handlers/log children, closes PodHTTP/ListGateways then ClusterService installers/token jobs, removes owned temp after joins. Never close engine/manager/bus/Store. Root wraps this close ahead of manager and Usage shutdown. Constructor failure unwinds the same partial owner.

Tests first: required dependency/marker rejection before discovery; unavailable real shared Usage engine structurally retained; actual handler status/auth/methods and actual registry rows/events using temp SQLite/secrets; managed/MCP/share source refusal order; explicit private executor and locator (empty Path/SystemBins) prove no installed discovery; shared injected secret identity and source kubeconfig ownership; accepted stalled body/log cancellation and join; borrowed engine/Store survive Close. Root later owns actual mount, private executable bridge, real ClickHouse collector rows and UI assertions. This plan does not propose actual cluster/user kubeconfig/network access or production default-disabled scheduling.

## Approved helper implementation checkpoint

The coordinator approved only `internal/daemon/k8s.go` plus private tests. The helper is now physical with the exact constructor above. It refuses missing parent/Store/auth/policy/manager/bus/secrets/engine/Home and the validation marker before constructors; borrows the exact Usage engine even when offline; builds real cluster/token/install/cache/gateway/pod/dashboard/fleet/collector/supervisor services; and retains actual full auth, managed-write admission and manager-backed session creation. Source dependencies remain the frozen APIs documented by the K8s owner in `docs/parity/kubernetes.md`. No application.go/server.go/BootOptions edit or daemon mount was performed by this worker.

Tests first observed the undefined helper APIs in `/tmp/otto-daemon-k8s-helper-red.log`. The first compiled gate exposed an incorrect test assumption: open offline Usage Reinit returns Upstream, not nil. The lifetime test now proves a real configuration transition after K8s Close; Usage's closed branch returns before that mutation. This was a fixture correction based on `usage/engine.go`, not a production workaround.

Two additional source-environment boundary tests failed before their corrections: the locator initially consulted later process PATH (`/tmp/otto-daemon-k8s-env-focused-red.log`), and absent captured PATH initially became empty PATH/current-directory lookup (`/tmp/otto-daemon-k8s-absent-path-red.log`). The helper now snapshots the supplied PATH and preserves the distinction between absent and explicitly empty. ToolLocator's nil means live process lookup, so the absent case is represented by a guaranteed non-directory path candidate while retaining its normal configured fallback locations. Explicit empty PATH still has its source current-directory meaning. Neither test executes a tool: a private rejecting executor records any attempted invocation.

Permanent private host tests cover actual SQLite registry creation/read and bus event, auth/global grants/MCP refusal before malformed JSON, status/HEAD/405/unknown fallback, exact shared offline engine ownership, temp directory cleanup, all required dependencies/marker refusal, captured environment isolation and canceled accepted extraction. The callback-join test verifies read deadline precedes Body.Close and Close cannot return until that callback finishes. Rejected authentication/closing bodies remain untouched. Fixture tool Path/Home/system bins/environment are explicit private values, and no monitor rows are enabled.

Root composition prerequisites remain unchanged: root must provide private K8s adapters to ordinary daemon/Run/native-probe fixtures before mounting, use the already selected Secrets instance and `application.usage.engine`, and close K8s ahead of manager/Usage/bus/Store. Production defaults remain source OS implementations and per-cluster monitor opt-in. Actual mount, private executable manager/log lifecycle, shared-secret EKS environment, actual ClickHouse collector rows and UI gates remain coordinator work; helper-level status/registry tests do not certify those end-to-end surfaces.

Final stable private gate (all eight TestK8sHost cases, no pending production/test edits):

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/daemon -run '^TestK8sHost' -count=1 -timeout=60s
```

Observed PASS2.149s, exit0; `/tmp/otto-daemon-k8s-helper-frozen.log`. No actual cluster, native CLI, installed tool execution, real engine or user profile was used. This is a helper-only gate, not a daemon mount or complete Kubernetes certification.

## Approved private adapter seam and pre-mount RED

Root separately approved the sole `BootOptions.Kubernetes *KubernetesAdapters` field and its new `k8s_adapters.go` definition: Environment, Executor and Locator only. No HOME/logger/auth/engine override exists in this public seam. `cloneKubernetesAdapters` rejects a typed-nil executor and independently copies environment/system-bin slices plus locator/Home/Path pointer storage, preserving nil and explicit-empty distinctions. Root must clone before retaining/mapping adapters into the already approved helper options; nil selects actual source production defaults.

Ordinary integrated fixtures bind adapters after their existing configure callback, preserving the final selected Home and an explicitly supplied Kubernetes pointer. The sealed Store/template and provider-facts helper remain untouched. Successful Run helpers also supply explicit private environment, rejecting executor, private tool PATH/Home and empty system-bin list. Desktop main's only additional behavior is the Kubernetes literal option hook: ordinary build helper returns nil; probe build helper supplies private rejecting OS adapters. External real-ClickHouse interoperability fixtures independently decline Kubernetes execution/discovery. No user kubeconfig or installed executable is invoked by those adapters.

The tests first compiled RED on missing BootOptions.Kubernetes/KubernetesAdapters/clone APIs (`/tmp/otto-daemon-kubernetes-adapters-red.log`). After implementation, `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/daemon -run '^Test(Kubernetes|K8sHost|UsagePrivate|UsageProduction)' -count=1 -timeout=60s` passed in2.219s (`/tmp/otto-daemon-kubernetes-adapters-green.log`). This includes explicit fixture boundaries, final configured Home, cloning/typed-nil/empty semantics, and the existing eight K8s host cases.

New `k8s_mount_test.go` targets only actual application.handler and persisted registry rows. It does not compose another K8s router. Before root mounting, focused race command `-run '^TestIntegratedKubernetesMounted'` compiled then failed as intended: unauthenticated GET `/api/v1/k8s/status` returned404 instead of401; a nonroot member returned404 instead of403 (package0.967s, `/tmp/otto-daemon-kubernetes-mounted-red.log`). Remaining assertions cover mounted root status/HEAD/405, unknown404, actual create/update/read/delete, grants and MCP denial before malformed JSON. They are pending root's actual mount and rerun; the initial404s are not proof of those later assertions passing.
