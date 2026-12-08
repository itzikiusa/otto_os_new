Current implementation and scoped evidence are recorded in ORDERED_VALUES.md.
This initial plan and its real pre-implementation failure remain for provenance;
its future-tense steps are not a current blanket parity status.

# Persisted request Value order: retained initial plan

The source request Headers, Query and Auth are serde_json::Value. The selected
source daemon enables serde_json preserve_order. Object iteration therefore
retains insertion order (replacing a duplicate key retains its first slot).
Scripts can observe raw header-row object order through `__ctx.req.headers`,
which remains reachable by source user code. The public `pm.request.headers`
wrapper has fixed methods; its own Object.keys order is not this gap. Query and
Auth require retained Value serialization for persistence/GET/export, while the
source enabled_kv consumes arrays and apply_auth reads named fields. Do not invent
object-to-header/query materialization or a public pm.request.auth/query API.

Current Go request fields are `any`. HTTP wire decoding in wire_requests.go
converts those Values into Go maps; jsonText then sorts object keys while
persisting request rows. Reading rows with decodeValue also loses order.
script_values.go serializes the map again before the real confined pre-script.
Consequently `Object.keys(__ctx.req.headers[0])` can differ from source after a
fresh HTTP create→SQLite load→saved execution. The four selected real script
integration cases establish script execution, not this order property. Headers
expressed as arrays preserve row order; nested row objects still lose key order.
Auth/query ordered nested Values require the same retained representation.

Proposed focused follow-up after SSH/host activation:

1. Retain source-validated ordered Values only for request Headers/Query/Auth
   (and nested Values), using existing internal/orderedjson.Decode/Object and
   serdejson typed-to-Value number behavior. No second parser or global side
   table. Preserve direct Go map caller support with its explicitly unspecified
   original input order; do not pretend an already-created map has recoverable
   original insertion order.
2. Preserve ordered serialization at the existing request persistence boundary,
   update the concrete materializers/substitution/cloning helpers to walk both
   ordered objects and existing synthetic Go maps, and retain source duplicate,
   null, numeric and replacement semantics. Avoid broad unrelated DTO rewrites.
3. Stage a root-only actual confined VM regression that POSTs a newly-created
   saved request over the real HTTP handler with nonalphabetical nested object
   input, reads the real SQLite row, and checks full pre/post script outcomes
   (including raw header-row Object.keys, upsert replacement, nested values and
   passing a pre-script JSON string through variables to the post-script). Include
   source Query/Auth raw SQL/GET/export order assertions and subsequent PATCH
   persistence. No test-only raw capture replacing the actual saved path.
4. Run all original repository, scripts, HTTP and automation assertions plus
   source acceptance/rejection fixtures; root executes the same owned helper.
   Do not normalize ordered output or accept alphabetic order as equivalent.

No production ordered-value migration is claimed by this plan. Existing ordered
JWT claim traversal already uses the shared orderedjson leaf; request state is
still a separate, explicit gap until the full persisted path is verified.
