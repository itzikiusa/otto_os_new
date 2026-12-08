# Connection import discovery and host plan

Source: `otto-connections/src/conn_import.rs:938..1203`,
`http.rs:288..454`, source isolation/global-grant cases and server policy.
The existing pure 25-case/104-site parser ledger stays unchanged.

## Boundary

Add captured-home `NewScanner(home string)` with `Scan(source)` and
`Status(source)` in a new locator file. No `os.UserHomeDir`/ambient HOME lookup:
the daemon supplies the same captured source HOME. Source fixed macOS locations,
UTF-8 read-to-string semantics, all four tool order, null path/count when absent,
present malformed files retaining path/count0 and warnings, DBeaver workspace
merge/dedupe, DataGrip global-before-project and local UUID file behavior remain.
Project scan is source BFS depth0..4, 50 results, same skip/hidden directories;
symlink directory behavior follows source stat, with bounded depth rather than an
invented workspace boundary. No private fixture can discover the user's home.

Add `ImportProvider` implemented by the existing saved-connection handler:
`ImportHTTP(home string) (http.Handler,error)`. This borrows its resolver, shared
policy, repository, validator and secret store. It creates neither a second
credential mutex nor an alternative service. The returned handler serves only:

- GET/HEAD `/api/v1/workspaces/{id}/connections/import/sources`
- POST `/api/v1/workspaces/{id}/connections/import/scan`
- POST `/api/v1/workspaces/{id}/connections/import/create`

Method matching precedes auth. Source central auth/MCP/share and global View for
sources or Edit for POST precede extraction. POST Serde body extraction precedes
handler direct root/disabled rejection, followed by workspace Editor. Route path
captures must decode once and reject invalid UTF-8 before handler work. HEAD
executes GET semantics but suppresses body. Neither discovery route reads secrets.

Batch input is exact source ImportCreateReq/ImportCreateItem schema, including
default action=create, optional/default target/environment/read_only/section and
mandatory name/kind/params. Skip is recorded before action validity. Best-effort
create/update failures retain item names and source domain error strings. Create
rejects target_id; update requires it, gets/authorizes configure, checks kind,
merges object params, preserves first_command and falls back to existing section.
Actual existing h.create/h.update enforce fresh actor, source validation, owned
credential normalization/rotation and owner policy. No secret field is accepted;
source service normalization of explicitly supplied Mongo URI remains actual.

## Daemon and lifecycle

New `daemon/connection_import.go` composes only an actual existing same-profile
handler satisfying ImportProvider, actual Store/auth identity and captured HOME.
It repeats validation-only refusal before scanner construction and owns accepted
HTTP request admission/cancellation/body-close callbacks and joins on Close,
borrowing the existing connection handler/Store. Root owns application dispatch
and constructor wiring later. No daemon/app/features changes by this worker.

## Private tests before production

Temporary HOME fixtures cover every fixed path, global/version ordering,
DBeaver merge, DataGrip UUID local joins/BFS skip/depth/50-cap, unreadable/missing
and invalid UTF-8, malformed-present status, symlink source behavior, dedupe.
No source user files are inspected. HTTP checks preserve all three original
nonroot-admin denial assertions and the actual mixed create/update/skip/failure
source case, retained credentials/first_command/environment/read_only/global
rows. Additional guards include extraction precedence, stale disabled actor,
MCP/share, method/HEAD, path Unicode, validator and secret failures, same-lock
serialization. Daemon private tests use real FileStore/actual handler/Store,
private captured HOME and stalled body shutdown; no installed CLI/network/native.
Root-only later mounted test must first reproduce actual404 before mounting.

## Coordinator mount decision

The root will retain the actual existing mountFeatures closure together with the
original ProfileExporter and call it for the three import bindings. That closure
preserves generic resolve → scratch-family rejection → cached auth context →
original connection resolver/managed-write check → global feature extraction order.
The standalone ImportHTTP/helper intentionally mirrors source api_router semantics;
it does not duplicate the host scratch or managed-session guard. Its private
application overlay retains the scratch404 assertion for the actual mount.
