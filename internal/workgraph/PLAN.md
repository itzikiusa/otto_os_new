# Workgraph Implementation Plan

> **For agentic workers:** Use superpowers:executing-plans inline, task by task. The coordinator owns integration, manifests and native checks; do not spawn workers or modify other parent services.

**Goal:** Port the actual Mission Control workgraph repository/service and unblock the transcript artifact mirror with real persistence, audit and events.

**Architecture:** Root package `internal/workgraph` owns source domain types, exact SQL repository and service. Subpackages `artifacts` and later `projector` depend on that service; HTTP remains a separate adapter. Reuse state.Store, core errors/IDs, chronotime, serdejson, events and shared transcript/session models. No new migrations are needed: source0083/0126 and later indexes already exist.

**Tech Stack:** Existing Go/sqlite3/Gin infrastructure and project `dev/go` wrapper; no new dependencies or manifest edits.

## Source inventory and scope

Reference revision: `1f2ef5417569cd885d4768c34f10deca770c4b6d`.

- `otto-state/src/workgraph.rs`: seven string enums, source-specific status normalization, full item/edge/event/artifact/approval/detail/summary/graph DTOs,full public DAO surface plus no-op comparison and LIKE escaping. Preserve Chrono timestamps, flattened detail JSON, null versus empty and exact database error labels.
- `otto-workgraph/src/{normalize,service}.rs`: ASCII-only risk heuristic;13 public service methods including construction/repo access. Mutations append source audit payloads and emit only at source call sites. Audit errors are best-effort after successful mutation; do not invent a transaction spanning them.
- `otto-server/src/transcript/artifacts.rs`: session-kind item lookup; exact transcript→work artifact kind mapping; path before URL; NULL distinct from empty reference; indexed single probe and one batch keys read; silent best-effort behavior.
- `otto-server/src/workgraph_projector.rs`: live session/status/trail signals, swarm/loop/workflow/review/PR/product projections; status-churn suppression, batched unchanged-session reconcile, source boot backfill, lag healing,300s/default1800s safety cadence and0-disable override. Usage cost is on-demand/user-triggered only, never on the event hot path.
- `otto-server/src/routes/workgraph.rs` and `docs/contracts/api.md` Mission Control section:9 routes, mission_control View/Edit feature grant plus workspace Viewer/Editor, unknown query enum silently ignored, invalid write enum rejected, workspace-scoped404 and pending-approval conflict. HTTP/detail cost/backfill depend on real projector/usage services.

## Task1: Full repository + service (first deliverable)

Files: `enums.go`, `models.go`, `scan.go`, `repository.go`, `items.go`, `events.go`, `edges.go`, `artifacts.go`, `approvals.go`, `queries.go`, `normalize.go`, `service.go`; corresponding focused tests and `PARITY.md`.

- [x] Write private-state tests retaining every source unit assertion: enum/status/risk mapping; idempotent natural key; human risk/goal preservation; COALESCE updates; true no-op does not change updated_at; literal LIKE escaping; approval/summary; edges/detail/graph; artifact NULL/empty uniqueness; grouped approval/index plans.
- [x] Observe RED with `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/workgraph`.
- [x] Implement exact DAO and source service behaviors. The store serializes writes but source multi-statement atomicity is not strengthened silently. Keep400-source batching, active/approval definitions, sorting/limits, finite-cost rules and strict decoding.
- [x] Verify source create/status-change-only signals, silent title/cost refresh, correct audit actors/payloads, high-volume quiet ingest and idempotent edge/artifact behavior. Notably AddEdge does not actually audit despite its source comment; AddEdgeEmit does. Repeated AddArtifact service calls do append audit events even on repository conflict; the mirror must probe first.
- [x] Run bounded package race gate and report exact evidence; freeze shared API for transcript consumer.

## Task2: Actual transcript artifact mirror

Files: `artifacts/mirror.go`, `artifacts/mirror_test.go`.

- [x] Confirm transcript owner's typed hook; confirmed concrete `*artifacts.Mirror` in transcript HTTP/live-tail options: `New(parent,*workgraph.Service)`, `Register(ctx,sessionmodel.Session,transcript.Artifact)`, `RegisterAll(ctx,session,[]Artifact)`, owned `ScheduleAll(session,[]Artifact) bool` and `Close()`. ScheduleAll clones its admitted snapshots before launching; Close cancels/joins before state closes.
- [x] Write/observe RED using actual private state, canonical projected session item and transcript fixtures. No synthetic success when item is absent.
- [x] Port exact mapping/probes/batch set semantics and failure handling. Preserve source service audit amplification quirk while ensuring already-known mirror artifacts produce no extra audit.
- [x] Race-test single/batch concurrency, NULL/empty refs, absent item, kind mapping/path precedence, workspace scoping and silence on failure. Notify transcript owner/root before mounting.

## Task3: Scope projector/HTTP dependencies with coordinator

Files, after scope approval: `projector/{session,trail,loop,reconcile}.go` + tests; separate HTTP adapter path chosen with root.

- [x] Implement source session/external-trigger classification/upsert/artifact/trail projection against existing actual sessionsrepo/workspaces/event bus, including400-source reconciliation and unchanged statement-budget assertions.
- [x] Inventory explicit actual read-service inputs for swarm projects, goal loops, workflow runs, reviews/derived PRs, product stories, Otto runs and usage totals. Those parent implementations are not currently present as usable Go services. Do not create generic JSON row readers or report a partial backfill as full success.
- [ ] Agree typed missing-source integration with owners/root before porting the remaining projection/HTTP backfill surface. Keep source normalization pure now; do not expand into those parent services.
- [ ] Root mounts only concrete completed services. Source9-route HTTP, complete backfill, usage refresh and all cross-feature event projections remain pending until their actual dependencies exist.

## Verification boundaries

Only disposable SQLite profiles and source fixtures are used. No daemon, source state, real agent, native usage process or production system is accessed. Manager/nudge remain frozen. Each behavior change gets observed RED then focused GREEN; final evidence lists pending projection/native/HTTP dependencies explicitly. The coordinator reviews this plan before production implementation; no commits/publishing are part of this scoped handoff.

## Reactivated remaining source projection (2026-10-24)

The coordinator approved replacing the earlier missing-parent boundary with actual
now-present services. Keep the completed repository/mirror APIs unchanged.

1. Port shared `swarmrepo` typed Swarm/SwarmProject reads from the exact source
   converters/query ordering, preserving JSON/Chrono/null values. Only get/list
   prerequisites are implemented now; no successful Swarm runtime is fabricated.
2. Add exact Goal/Workflow/Review+derivedPR/Product/Swarm projection mappings and
   actual parent reads. Workflow progress emits only on status changes and forgets
   settled IDs; head reads never parse comments/nodes unnecessarily. Artifacts
   probe before adding; work-item IDs supply all FKs; PR0 never becomes a PR.
3. Compose one whole projector over concrete repositories and selected Store.
   Reuse session/trail logic and source cadence/lag/owned lifetime. Boot and
   periodic backfill enumerate actual parents, cap workflow history at5 and
   review heads at50, and never call usage on the live/background path. Product
   ListStories is a shared neutral repository method owned by inventory_tests.
4. Add actual usage.Engine on-demand single-item/batched cost refresh and satisfy
   the real HTTP Host only after all source readers exist. Preserve source
   single-cost >0 versus batch finite/nonnegative asymmetry and500-item cap.
5. Source original pure/assertion mappings plus private actual migrated SQLite
   tests cover event/reconcile/idempotence/status/artifacts/query budgets. Root
   owns daemon mounting, actual usage/native processes and final combined gate.

RunWithOtto already records its own actual rows in its runtime. The pinned source
whole projector does not enumerate those rows, so no new backfill surface is
invented. Independent Automation review fixes temporarily take priority; its
runtime stays frozen after the unchanged probes pass.
