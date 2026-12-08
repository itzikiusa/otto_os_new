# Shared JSON import correction

The pinned source `otto-dbviewer/src/import.rs::parse_rows` materializes a fresh
`serde_json::Value` before `parse_objects` or any insertion. Production Cargo
unifies `serde_json/preserve_order` (explicitly selected by `otto-design`), so
object keys retain insertion order; duplicate values replace their first slot.
The previous Go `UseNumber`/map/sort implementation did not match this boundary.

The common parser now delegates to existing `orderedjson.Decode`, then unions
ordered object keys. SQL literals use the existing ordered serializer, preserving
already selected f64 bits exactly once, integer/u64 kinds, signed zero, nested
object order and strings. No decimal formatter, JSON parser, input schema,
ClickHouse native codec or raw transfer behavior was changed. CSV/TSV parsing
and inference remain separate. JSON syntax diagnostics strip the shared visitor's
path prefix, matching the direct source serde call.

The necessary downstream Mongo adapter adds only recognition of the shared
ordered object in its existing `objectFields` visitor. That preserves nested
BSON order and the existing Extended JSON conversion, instead of allowing an
unknown nested container to become a null value. No real connection or Mongo
execution is required by its converter test.

Source-specific predicates retained in `TestOriginalSourceJSONUnionAndNDJSONPredicates`:
`sparse_json_import_keeps_small_union_order_and_nulls` (columns plus every row),
`parse_ndjson_keeps_json_types_and_unions_keys` (column union and both typed rows).
Other existing importer tests remain present. One incorrect Go-only sorted-map
expectation in `TestJSONObjectUnionMissingNullExactNumbers` changed from
`a,z,b` to source `z,a,b`, with its exact max-u64 cell index moved accordingly.
No assertion was removed; its missing-cell predicate remains. This is an explicit
correction of the earlier standalone BTreeMap assumption, not evidence that all
sixteen original import test groups have now been individually reconciled.

`TestSourceJSONValueAcceptanceOrderAndDuplicateMaterialization` rejects numeric
overflow, lone surrogate and excessive recursion in both JSON and NDJSON.
`TestJSONImportUsesPinnedSourceNumericMaterializationExactlyOnce` reuses the
existing five pinned source number fixtures and verifies nested SQL literals.
`TestImportEntireJSONRejectedBeforeAnySQLOrDocumentWrite` runs the actual service
and private migrated state with explicit counting boundaries: a valid first row
plus invalid later row and batch size one must produce an Invalid error, zero SQL
and document calls, and no write history. This checks whole-file parsing before
any insertion; it does not simulate successful native database acceptance.

Observed RED: `/tmp/otto-import-json-red.log` (importer0.446s, service0.744s,
Mongo converter0.304s). The coherent overlay then passed the new regressions and
all six preexisting pure importer groups: importer1.265s/service1.744s/Mongo1.310s,
`/tmp/otto-import-json-green.log`. Physical affected checks follow separately.
No external engine, credential, user profile, network, native command or Rust
build was used in these regression tests.

Final physical affected race gate: importer1.153s, service1.707s,
Mongo converter1.184s, encoded ClickHouse Decimal checks1.394s, exit0,
`/tmp/otto-import-json-physical.log`. The filter retained existing import host
cap/role checks, SQL batch/partial-summary checks, Mongo delimited-vs-JSON type
checks, all existing pure importer groups, the new JSON tests, and all
`TestApprovedDecimal*` encoded cases (including the 1,021-case matrix and typed
bulk coefficient/scale proof). This was a selected affected gate, not a full
all-driver or real-server replay.
