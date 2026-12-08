# Mission Control workgraph

Reference revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`:
`otto-state/src/workgraph.rs`, `otto-workgraph/src/{normalize,service}.rs`,
`otto-server/src/{workgraph_projector,transcript/artifacts,routes/workgraph}.rs`,
`docs/contracts/api.md` Mission Control section.

## Implemented storage and service

The root package owns all source workgraph enums/DTOs and public repository
operations. It borrows the actual state.Store and reuses installed0083/0126
migrations and later indexes, core IDs/errors, Chrono and shared serde number/
value validation. No schema change, alternate database or generic CRUD facade.

| Source surface | Go implementation |
| --- | --- |
| enum strings/serde, WorkStatus::from_source, risk | enums.go, normalize.go |
| item/detail/edge/event/artifact/approval/summary/graph DTOs | models.go, json.go |
| row conversions, strict enum/Chrono/JSON decoding | scan.go |
| find_by_source(s), upsert_changes/item, get/list/patch/status/cost | items.go, queries.go |
| audit append/touch/read | events.go |
| directed edge insert/detail | edges.go |
| artifact insert/read/indexed probes/key-set | artifacts.go |
| request/decide/list approval | approvals.go |
| detail, workspace summary, grouped counts and batched graph | queries.go |
| record(_created), ingest_event, session status, edges, artifacts, cost, approvals, patch | service.go |

Natural-key upserts retain human goal/risk on updates, preserve COALESCE fields
when absent, overwrite nullable owner, and skip a truly unchanged row without a
write/refetch. Source check/read/write boundaries remain separate; there is no
invented multi-statement audit transaction or automatic race retry. Source IDs,
exact error labels, limits, sorting and workspace lookup rules are retained.

Record emits on create/status changes only. Title/cost-only refreshes stay quiet.
Audit errors after successful mutations are best-effort. IngestEvent is quiet;
AddEdge has no audit despite its source comment; AddEdgeEmit does. AddArtifact
is repository-idempotent but the service appends an audit even on conflict and
never broadcasts. This source quirk is why mirror/projector paths probe first.
RecordCreated returns the item from before its subsequent audit touch, as source.

NULL and empty artifact refs are distinct; INSERT...ON CONFLICT DO NOTHING
covers both the composite unique constraint and partial NULL-ref index. Conflicts
return the original row without replacing title/payload. HasArtifact uses IS ?;
ArtifactKeys reads raw kind/ref pairs without payload decoding.

Payloads materialize serde Value semantics: strict source number/string/depth
validation, duplicate last-wins objects, source insertion order and shared source numeric
normalization. Typed cost fields retain f64 serialization, including integral
`.0` and nonfinite→null. Detail JSON flattens the item without swallowing sibling
edges/events/artifacts/approvals. All stored timestamps use chronotime.Time;
leap identity is not narrowed to time.Time.

The repository's unscoped per-item reads are intentionally source-level methods;
API callers must first authorize and GetItem(workspace,id). No new DAO role
policy is invented. Source pending-approval detail counts by item while graph
counts by workspace, including deliberately mismatched-row source fixtures.

## Transcript artifact mirror

`artifacts.New(parent,service)` requires the concrete service. Register and
RegisterAll synchronously perform source best-effort mirroring. ScheduleAll
admits and deep-clones session/artifact snapshots before launching an owned
worker; Close cancels/joins it before borrowed state closes. HTTP request
cancellation does not orphan accepted jobs. No item is fabricated when the
session projector has not created one.

Only the session-kind source key is used, preserving the source exclusion of an
external_trigger item. PR→pr, report→report, URL→link, file/image→file. Path wins
over URL even when empty. Single registration's failed existence probe falls
through to insert; batch key-read failure stops the batch. Batch keys are marked
before insert, preserving source failure handling. All mirror failures are quiet.
Concurrent callers preserve artifact uniqueness, but source audit writes are not
advertised as a transactional exactly-once side effect across concurrent probes.

## Verification and remaining boundaries

Observed initial RED: missing actual repository/domain/service APIs. Subsequent
actual SQLite RED exposed scanning driver strings into Go1.27 json.RawMessage;
scanner now converts from TEXT through shared strict Value materialization.
Further REDs proved raw duplicate/numeric lexemes were incorrectly persisted and
nonfinite f64 failed JSON encoding; both were corrected before full race checks.
Mirror tests observed missing concrete Mirror/New before implementation.

Tests retain source enum/status/risk assertions; natural-key/no-op/COALESCE and
human fields; literal percent/underscore/backslash searches; approval conflict,
summary, edge direction/detail/graph; NULL/empty refs and oldest0126 migration
cleanup; strict corrupt rows/leap dates; quiet versus emitted service mutations,
audit actors/payloads and successful mutation despite audit failure.

The graph test records delegated actual SQLite reads:600 nodes require4 queries
(items, grouped approvals, two500-node edge batches), and600 source keys require
2 indexed400-source batches. It verifies workspace approval isolation, drops
cross-product source matches and checks indexed artifact/approval plans. A real
SQLite BEFORE UPDATE abort trigger proves no-op upserts execute no update.

Mirror tests use actual private migrated state and the real service, checking
mapping/path precedence, payload identity, repeated single/batch dedup without
audit amplification, absent/workspace/external-trigger exclusions, concurrent
uniqueness, snapshot ownership and cancellation/join behind a real blocked writer.
No user state, real agent, source daemon, network or native usage process is used.

Source HTTP9-route auth/extraction and complete multi-feature projector/backfill
remain separate integration work. The approved next bounded phase is actual
sessions/trails projection only. Swarm/loops/workflows/reviews/product/OttoRun and
usage need genuine reader services; a partial session reconcile must never be
reported as complete Backfill success. Root owns mounting and combined gates.

## Bounded actual sessions/trails projector

`projector.NewSessions(parent, service, sessionsrepo, workspaces, events,
...SessionOptions)` starts only the completed sessions/trails slice: live event
subscription, off-startup boot session reconcile and the session safety timer.
ReconcileSessions/ReconcileAllSessions explicitly name their bounded scope.
There is no full-workgraph Backfill/ok response or absent-reader callback.

Source normal user agents project to session; channel agents to external_trigger
with integration owner; archived/connection/internal-source rows are skipped.
Blank titles fall back to provider session, repository context is the CWD,
normalized status and ASCII risk use the shared service domain. The deep-link
artifact attaches to the new WORK ITEM ID, never the source session ID.
Live creates attach it only on creation; an existing live item avoids the probe.
Reconcile heals missing artifacts, uses SQL archived/kind filtering and one
FindBySources batch; unchanged rows skip writes/refetch/per-row probes.

Create/status/remove events project source mutations. Only tool/command/skill
trail events become quiet agent tool_call audits carrying kind/summary; other
parent events and the projector's own WorkGraphUpdated are ignored. The event
path does not invoke any usage/native process. Lag sets a flag for the next
reconcile. Default300s ticks require lag or1800s since full session reconcile;
other explicit cadences run a full SESSION pass every tick;0 disables only the
periodic session timer. Source comparison is based on the value300, including
an explicit300 override. U64 parsing/comparison stays unsigned; wide interval
waits use cancellable chunks rather than wrapping Go nanosecond durations.

This Go projector owns and joins boot/live/periodic workers plus admitted direct
reconciles. Close it before manager/state. It subscribes before exposing the
constructor result. All dependencies are actual typed services, not generic
readers of missing parent modules.

Observed RED: missing SessionProjector/SessionUpsert/cadence APIs. Actual tests
use private migrated state and a delegating SQLite driver probe, not fake rows.
The source64-row fixture projects normal/channel agents and excludes60 archived
rows, a review sub-agent and a connection. The unchanged pass uses exactly2
actual SQLite statements. Deleting a private artifact proves live existing-item
updates skip repair while reconciliation restores it. Live create/status/remove
and actual persisted tool trail events are verified.

A held real writer blocks live status projection while a small actual event
ring drops a subsequent session-create signal. The receiver reports26 skipped
events; a short private timer with the source300s cadence decision heals that
missing session before the1800s safety window, proving the lag path. A separate
observed RED showed a U64 cadence wrapping into signed immediate-due; unsigned
comparison and chunked owned waits fix it. A wide wait cancellation regression
checks teardown without sleeping for the interval.

Final full-tree bounded race:
`GOMAXPROCS=2 dev/go test -p 2 -race ./internal/workgraph/...`
PASS workgraph3.682s, artifacts2.292s, projector2.049s. The added test-only wide
wait cancellation case is verified in a subsequent focused projector run;
no production changes followed the full-tree pass. Remaining source projections,
full backfill, usage refresh and9-route HTTP remain explicit pending gates.
The final test-only focused gate `GOMAXPROCS=2 dev/go test -p 2 -race
./internal/workgraph/projector` passed2.148s, including wide cancellation.
All workgraph production files are frozen for coordinator composition.

## Full remaining projector checkpoint

The earlier bounded-only boundary above is historical. The now-physical whole
`projector.New` reads actual Swarm/Goal/Workflow/Review+PR/Product repositories,
reuses session/trail projection and source cadence, and directly implements the
HTTP host with actual usage.Engine on-demand refresh. See projector/COMPOSITION.md
for exact construction, replacement of the old session-only subscriber and
root actual cost-fixture receipt and remaining daemon/independent/scale/UI gates. RunWithOtto retains its
source-owned direct projection. No parent runtime success is fabricated.

The original author assumption that generic Value objects were sorted was
incorrect for the actual daemon's unified serde_json preserve_order feature.
An actual SQLite regression failed0.468s on nested/duplicate insertion order;
materialization now delegates existing orderedjson Decode/Marshal. The numeric,
duplicate and invalid-value assertions were retained with corrected source order.
A second actual regression failed0.480s for edge/artifact/approval/note literal
audit field order; those source callsites now build ordered fields through the
same shared library. No second parser, source Rust build or new dependency was
introduced. The full bounded combined race then passed as recorded in COMPOSITION.
