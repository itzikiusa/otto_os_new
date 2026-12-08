# Mission Control HTTP adapter

Pinned reference: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-server/src/routes/workgraph.rs`; global authorization comes from `policy.rs` and `auth.rs`. The existing workgraph repository/service implements persistence, audit and event publication; this adapter never writes parallel tables.

## Implemented routes

All paths begin `/api/v1/workspaces/{wid}/workgraph`.

| Method | Suffix | Source operation |
|---|---|---|
| GET/HEAD | `/summary` | Repository summary |
| GET/HEAD | `/items` | Typed source filters and repository list |
| GET/HEAD | `/graph` | Same filters and repository graph |
| GET/HEAD | `/items/{id}` | Scoped item, actual cost host when relevant, flattened detail |
| PATCH | `/items/{id}` | Service annotation with source audit/event |
| POST | `/items/{id}/edges` | Both endpoints checked in workspace, service edge/audit/event |
| POST | `/items/{id}/approvals` | Scoped item, actual effective requester, service pending approval |
| POST | `/approvals/{aid}/decide` | Human credential class, source decision synonyms, service transition |
| POST | `/backfill` | Required whole projector/usage host, then actual repository summary |

Source authorization order is preserved: authentication, restricted token checks, required host request guard, Mission Control view/edit grant, path/query/JSON extraction, workspace viewer/editor role, domain operation. `NewPolicy` requires the concrete store plus host request guard; the host must provide existing global managed-session/read-only enforcement. Decisions independently enforce the source human-only credential classification. Grants and workspace roles are fetched each request. Source root identity membership bypass remains distinct from withholding agent root authority for consent.

Source optional annotation/reason/note strings accept null; missing/null leaves an annotation unchanged, empty string sets an empty annotation. Shared `httpjson` implements Serde object/sequence extraction, duplicate-field errors, unknown-field skipping, media/body limits and plaintext extractor diagnostics. Query parsing preserves source signed i64 limits, duplicate recognized fields, ignored unknown enum values, literal form decoding and nonblank query retention. Core problem serialization preserves source prefixes. Routes have strict trailing slash/method matching and HEAD suppresses bodies.

## Genuine host boundary and remaining integration

`Host.BackfillWorkspace` must read **all** source parent services; `RefreshSessionCosts` and `RefreshItemCost` require actual usage. The bounded session/trail projector deliberately does not satisfy this interface. There is no successful substitute or generic projection callback in production.

Until a concrete whole host exists, POST backfill returns explicit conflict before any mutation. GET detail for session/external-trigger items likewise refuses explicitly rather than returning a fabricated refreshed cost. Non-session detail follows the source cost-refresh no-op and works without a host. This explicit refusal is a temporary development deviation from the fully composed Rust daemon and remains pending; full backfill/usage success is **not** claimed. The coordinator owns daemon mounting and eventual genuine host implementation.

## Verification

`http_test.go` uses isolated real migrated SQLite state, actual identities/API/session/share/MCP tokens, feature grants and workspace membership, real workgraph service and bus. It covers summary/list/graph/detail, annotations, edges, approval transitions, audit and publication effects, cross-workspace refusal, human-only decisions, read-only managed sessions, token restrictions, extraction ordering, null/sequence/duplicate JSON contracts, query bounds/duplicates, routing/HEAD, fresh grant/role changes and pre-mutation missing-host refusal. No real agents, native usage engine, production state or fake successful whole host is used.

Observed test-first RED: missing `New`, `Options`, `NewPolicy`. Later semantic RED: optional null annotation rejected422 instead of source200; corrected explicit schema nullability. Initial broader focused race passed2.399s before final publication assertions; final evidence is reported to coordinator separately.

The complete concrete projector host is now physical in workgraph/projector; an
actual HTTP integration test passes this host over real selected-state parents
and an explicitly offline actual usage engine. Backfill projects real sessions,
detail preserves known cost when usage is unavailable, and closed-host backfill
refuses instead of claiming success. Root mounting/native execution remain
separate pending gates. The nil-host refusal path remains explicit.

Source feature policy uses GET alone for View: all Mission Control HEAD reads
require Edit, while credential write classification still excludes HEAD. The
actual View-GET200/View-HEAD403/Edit-HEAD200 regression failed0.470s before repair;
all original successful HEAD framing assertions remain, using an actual Edit
actor. Full HTTP race passed2.972s after that repair, and subsequent combined
concrete-host gate passed3.209s.
