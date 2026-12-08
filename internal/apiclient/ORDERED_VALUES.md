# Request ordered Values: implementation checkpoint

The source ApiRequest/Upsert/Execute Headers, Query and Auth are serde_json
Values; the coordinator's source oracle feature closure enables preserve_order.
`otto-state/src/api_client.rs::row_to_request` parses each JSON column using
`convert::json`, whose malformed-column error is Internal("bad json column: …").
`otto-apiclient/src/scripts.rs` passes raw header rows into the lexical `__ctx`;
source user code can observe their Object.keys order. The public
pm.request.headers wrapper has fixed methods, not arbitrary header properties.
The source enabled_kv consumes arrays only and auth reads named members.

The public Go DTO syntax is retained: Headers/Query/Auth remain `any` with normal
map/array views. Source-validated wire/DB/VM input is captured through existing
orderedjson.Decode into an immutable tree owned by that DTO. There is no second
JSON acceptance parser, global object registry, hidden map member, HTTP-controlled
native identity or raw-value authorization. Normal source numbers materialize
once; cloning observes only shared-Marshal-produced projections through
DecodeMaterialized. The source field wrappers keep typed DTO outer layout.

Each retained field associates its own public map views with their ordered
layouts. Public reflect.Value.UnsafePointer supports Map identity in Go1.27;
its result is used only as an opaque, GC-tracked comparison key. Entries strongly
retain the actual map, so removed views cannot be collected/reused during that
DTO's lifetime. There is no pointer arithmetic, dereference, unsafe write or
process identity use. The association is read-only after construction and rebuilt
for requestToExecute's deep clone. Same-content objects with different layouts
remain distinct when moved; primitive source f64 values retain materialized bits.
Normal Go map mutation concurrency remains the caller's existing responsibility.

Serialization reconciles the current public values against retained layout:
existing keys keep position, current replacements win and deleted keys stay
removed. Secret marker replacement/redaction cannot restore old values.
New arbitrary Go-map keys have no recoverable insertion order and use the prior
deterministic fallback. Actual source producers with a defined insertion order
carry it explicitly: OAuth preserves current Auth and appends access_token,
token_type, optional refresh_token in that order, before real SecretStore commit.
Fresh HTTP/PATCH/SQL/VM Values retain their actual input order independently of
this fallback; no sorted source output is accepted as equivalent.

Implementation cohort: ordered_values.go; private order state and JSON methods
for Request/UpsertRequest/ExecuteRequest; strict request row conversion and JSON
persistence; requestToExecute clone; real pre-script raw header transfer and
returned-header capture; OAuth named insertions. No UI/app/main/manifests or
script-engine/limits/SBPL changes are part of this cohort.

Observed evidence retained:

- Original fresh HTTP→actualSQLite RED: apiclient-request-ordered-value-red.log,
  three Headers/Query/Auth predicates, SHA256
  f132c83a4bf844d866790bccb45fbe9d324577cd58b65e810a37e647a91bd6f2.
- Missing private API RED: apiclient-owned-values-api-red.log. First compile
  failed missing encoding/json import: apiclient-ordered-values-initial.jsonl
  and coordinator api-client-actual-host-tunnels-scratch-bindings.log. Fixed;
  those failures are not converted into passing evidence.
- Initial corrected four-case gate: apiclient-ordered-values-corrected.jsonl.
- Independent actual REDs: /tmp/otto-apiclient-ordered-independent-red.log
  (moved row order and nine malformed stored columns), plus
  /tmp/otto-apiclient-ordered-independent-oauth-red.log (actual FileStore
  Snapshot/Commit Auth ordering). Original review controls remain unchanged.
- Author unchanged-control replay: apiclient-ordered-all-independent-author-replay.log,
  pass3.332s. Independent unchanged replay subsequently passed API3.321s/HTTP1.602s; durable reports/local/apiclient-ordered-independent-corrected.log SHA256 6ddc16620ca603a218ff8e737319907d90024a1d788d8e75543473a74d3f6abe. Review: docs/reviews/apiclient-ordered-values-review.md; original fixture bytes retained at their overlay target test paths.
- Broader private gate114passes/0fail/0skip across API13.278s/HTTP5.754s:
  apiclient-ordered-cohort-private.jsonl, SHA256
  5e92fa633a955ec172ab780e71aed21e8ef4c06ae1de8fedc1948ce5c28dda22.
  Includes original repository/OAuth/saved/step/automation/HTTP controls plus
  current mutations, identical-content/different-layout row movement, clone
  independence, numeric materialization, fresh SQL and GET/PATCH/omittedAuth.

Actual confined saved-path order gate is staged root-only in
apiclienthttp/ordered_script_actual_test.go, tag apiclientscripts. It requires
mandatory owned helper absolute path+SHA, creates through actual HTTP, reads the
real SQLite row, executes saved pre/post scripts, checks raw-row/upsert/nested
pre→JSONstring→post order and the header actually sent to a private HTTP peer.
No VM/helper execution was performed by this worker. The first coordinator attempt stopped before VM with503 because this fixture omitted the real AutomationEngine. The fixture now constructs NewAutomationEngine with that same Executor and passes both, as the actual daemon does; all order/confinement assertions are retained. The original failed report api-client-actual-confined-http-sql-script-object-order.log is preserved. The corrected coordinator execution passed the actual confined HTTP→SQLite→saved
pre/post gate (test0.29s, package1.648s), with all assertions unchanged:
reports/local/api-client-actual-confined-http-sql-script-object-order-configured.log,
SHA256 939c8e85b9a43daf130935d94c4b4401d9954b97be30fa9dac816a084061e262.
The independent ordered-value review above also passed; full scoped/application
acceptance remains separate.
Existing source53/kernel61 reports remain separate historical scope; this
checkpoint is not a whole API-client/resource/distribution certificate.
