# Full Mission Control projector handoff

`projector.New(parent, Options{Store, Service, Events, Workflows, Reviews,
Products, Swarms, Usage, ReconcileSeconds})` returns the actual whole-source
Projector. All persistence readers and the workgraph service/bus must use the
same selected Store; nil/missing/foreign dependencies are rejected. The source
Goal repository and existing session/workspace readers are constructed over that
same Store, without another database, manager, runner or secret authority.
`Products` is the shared productrepo.Repository; `Swarms` is the shared
swarmrepo.Repository. Swarm persistence expansion belongs to its assigned owner,
not to a private duplicate inside this projector.

New subscribes before returning and owns off-startup boot backfill, the source
live receiver and optional periodic safety reconciliation. Source cadence remains
300seconds/default1800second full safety net, lag-triggered full reconciliation,
explicit non300 cadence full passes and0 disabling only the timer. The original
session/trail logic, two-statement unchanged-session budget and chunked u64
waits are reused by the same runtime helper; the bounded NewSessions API remains
available and deliberately retains its limited name/scope.

The full source pass now reads actual sessions, Swarm projects+run cost sums,
Goal loops, five recent IDs per workflow,50 recent review heads+derived PRs, and
Product stories. A single-workspace pass filters stories from the source global
story list and does not enumerate other workspaces' other parents. No comments
or full run node payloads are parsed merely to project a head. The live workflow
status cache skips progress-only updates, forgets settled IDs and preserves the
source4096-entry clear behavior. Local PR0 reviews never invent a PR item.
Artifacts and edges use WORK ITEM IDs; probes suppress audit amplification,
including source nullable-reference uniqueness. Parent read/mutation failures
remain best-effort at source boundaries, rather than being replaced by invented
rows. The source Review repository supplies no verdict/summary fields in its
head today; no summary is fabricated to force a report artifact.

Public BackfillWorkspace(ctx,id), BackfillAll(ctx), RefreshItemCost(ctx,ws,item)
and RefreshSessionCosts(ctx,ws) own admitted work and join Close. The concrete
Projector directly satisfies workgraphhttp.Host; no successful callbacks stand
in for missing parent services. Usage refresh borrows the actual usage.Engine,
executes only on explicit detail/Refresh paths, and never runs on the live,
boot or periodic path. Single cost refresh requires cost>0; the batch accepts
finite nonnegative costs, including a real zero; both compare with source f64
EPSILON. The batch reads at most500 graph items and fetches totals once. Offline
usage preserves persisted costs exactly as source best-effort behavior does.

## Root integration

The current transcriptRuntime owns `.graph`, `.mirror` and a bounded
`.projector *SessionProjector` created before Reviews/Workflows are composed.
Reuse its graph/mirror and the application's existing usage.Engine, workflow
Store and Review repository. Instantiate Product/Swarm neutral repositories over
the same selected Store if their outer runtime has not yet been composed.

Stop/join the old transcript `.projector` before starting this full projector;
do not leave both subscribers running. The old Close is idempotent and may
remain in transcript teardown. A later root helper may own this full Projector
and actual workgraphhttp.New handler with Host pointing to it. Keep the existing
source HTTP authentication/policy/workspace checks. The helper must fence and
cancel/join original HTTP bodies AND response writes before closing this host;
the existing automatic profile/adoption guard must precede any constructor.

Close the full projector before its borrowed usage engine, event bus, Store or
other parent services. It cancels/joins live/boot/timer loops and admitted
backfill/refresh operations. RunWithOtto already records its own real runtime
rows; the pinned projector does not enumerate it, so no extra backfill is
invented. No application.go or daemon mounting file was edited by this worker.

## Evidence and remaining gates

Whole private suite after source audit-order repair:
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 -overlay
/tmp/otto-workgraph-full-overlay.json ./internal/workgraph/...
./internal/workgraphhttp -count=1`
PASS workgraph3.905s/artifacts2.110s/projector4.446s/http3.209s. These identical
staged files were then published. Tests include actual parent SQLite rows,
original source policy/pure/session assertions, public live events, five-run and
50-review limits, workspace scoping, actual concrete HTTP host, offline actual
usage owner, foreign authority refusal, and cancellation/join behind a real boot
writer-pool wait. Worker tests run no CLI, agent, native usage or user profile.

`usage_native_test.go` is an opt-in root-only actual ClickHouse gate, not executed
by this worker. It requires explicit existing OTTO_USAGE_TEST_CLICKHOUSE and
fresh temporary engine/SQLite data. It commits real usage events through durable
ingestion and checks actual single/batched cost refresh, zero-cost asymmetry and
non-session exclusion. No download/discovery/fake totals are used.

Root command (existing selected binary must be supplied):

```sh
OTTO_USAGE_TEST_CLICKHOUSE=/absolute/existing/clickhouse GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,workgraph_native ./internal/workgraph/projector -run '^TestCoordinatorWorkgraphActualUsageCostRefresh$' -count=1 -v
```

Separate production-only `GOMAXPROCS=2 dev/go build -p 2 -tags sqlite_fts5
./internal/workgraph/... ./internal/workgraphhttp` exited0. Native-tagged fixture
compile-only passed1.612s with zero tests executed. `source-provenance.json` maps
all six original projector test regions/assertion locations to retained Go tests
and records exact source/Go hashes; it is author evidence, not independent
certification.

Root executed the unchanged actual native cost fixture successfully: package
2.736s, fixture1.16s, `reports/local/workgraph-actual-clickhouse-cost-refresh.log`.
The selected existing binary used fresh engine data, which the fixture cleaned
up; the source private input cache was untouched. This proves that bounded
cost-refresh fixture, not whole usage or UI parity.

Actual daemon mounting/lifecycle, independent per-assertion review, full scale
and preserved Mission Control UI/browser behavior remain pending. The evidence is not whole-product/9.8 parity certification.


## Daemon helper (published, root mounting pending)

`composeWorkgraph(ctx, store, tokens, policy, bus, workgraphHostOptions{
Transcripts, Usage, Workflows, Review, ReconcileSeconds})` validates actual selected
state and borrowed live parents before side effects, and refuses the validation-only
migration marker before retiring any subscriber. The helper retains exact
`transcripts.graph` and `transcripts.mirror` pointers. It closes/joins the old
bounded `transcripts.projector` before constructing the full projector. A later
construction failure aborts startup; it does not silently restart a partial host.
The returned runtime's `.projector` is the actual workgraphhttp.Host; no extra
manager, runner, usage engine, database or mirror is constructed.

`dispatchWorkgraph(next, runtime)` covers the source eight templates, nine
explicit method bindings and four implicit HEAD bindings. Other methods on exact
paths reach the leaf's 405; a trailing slash does not match. Add `workgraphRoutes`
to the daemon's central route guard inventory. No separate Start is required:
source constructor boot/live/reconcile is metadata projection, and the validation
marker is checked before it starts.

Close the workgraph runtime before transcripts, usage, workflow/review parents
and Store. Close first fences and cancels accepted HTTP work, interrupts original
request bodies and response writers on caller or owner cancellation using both
read and write deadlines, and joins cancellation callbacks/requests before closing
the full projector. It never closes the borrowed graph/mirror or other parents.
Late rejected bodies remain caller-owned; HEAD errors have no body.

Source feature_guard ordering is credential/MCP restriction, credential class,
managed read-only, share Scope, feature grant, then handler workspace/extraction.
The original leaf's early Scope guard was reproduced as a semantic RED (guard
calls0 instead of1), then moved between concrete-policy guard and grants; custom
policies retain a final scope fence. Existing source HEAD Edit semantics remain.
Actual private managed, MCP and share credentials are exercised at this helper.

Focused staged publication replay passed daemon3.831s, artifacts1.335s,
projector1.672s and HTTP1.876s. Original-response/body owner and caller cancellation
and late admission tests use actual temporary state without agents or native
processes. Root app mounting and independent helper review remain pending.


After publication the full physical leaf replay (no overlay) passed
workgraph3.647s/artifacts2.190s/projector4.163s/HTTP3.287s with the same race/tags
and all original tests retained. New AvailableFor/ActiveFor tests validate exact
service identity and owned lifetime without queries or side effects.


Subsequent coordinator receipts supersede the earlier pending mount/review:
root actual Mission app-mounted fixture passed4.315s. Independent reviewer
state_inventory reported no actionable production findings, final physical leaf
race graph3.831/artifacts2.302/projector4.499/HTTP3.263 and unchanged host controls
3.657s. Its additive independent_review_test.go retains the source1125–1137
changed-session actual UPDATE/no per-item artifact SELECT predicates using real
Writer and Reader tracing. See docs/reviews/workgraph-independent-review.md.
These receipts close their bounded assertions; scale, complete markup/UI and
whole-product quality remain separate gates.
