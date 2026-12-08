# CloudWatch metrics pure leaf

Reference: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-aws/src/metrics.rs`.
Ownership is limited to `internal/aws/metrics/**`. The parent AWS package owns
30-second caching/deep copies, scratch paths/files, CLI transport, cleanup,
account selection and HTTP authorization. `Namespace.Feature()` supplies the
source grant metadata; this leaf makes no authorization decision or AWS call.

## Implemented source surface

- Exact37 catalog definitions: SQS10, EC212, RDS15. Namespace spelling,
  dimension keys and feature values are source exact. Returned catalogs are
  independently owned. EC2 CPU-credit filtering preserves unknown-kind versus
  explicitly non-burstable behavior and exact t2/t3/t3a/t4g family matching.
- Source range enum labels/durations, product periods and strict retention
  thresholds (>15 and >63days), using chronotime.Delta. Epoch alignment uses
  Euclidean flooring, including pre-1970 instants. Positive period is the
  source precondition; zero fails during alignment rather than looping forever.
- Exact dimension byte/ASCII bounds and resolve error ordering/messages.
  Query optionals preserve nil versus empty distinctions; range defaults only
  after the source namespace/dimension validation steps.
- One source metric-query JSON array and exact CloudWatch argv helper, without
  appending parent-owned --output json. Command timestamps drop fractions and
  preserve source UTC Z/leap identity. Dimension values never become paths.
- Dense inclusive aligned grid plus every returned off-grid/out-of-window point;
  strict RFC3339 timestamp parsing, UTC identity/order, zipped array lengths,
  first duplicate wins across repeated result IDs, missing catalog rows and
  null gaps. Canonical map/slice/json.Number input matches the parent's CLI
  decoder; number materialization uses shared Serde number semantics.
- Latest non-null current and min/max/sum/avg statistics, source negative-zero
  sum identity, copied summary values and source JSON null for nonfinite floats.
  Point/Series/Response serializers emit explicit optional nulls and empty Vec
  arrays. Unit/range derived-unit maps and source struct tuple/object decoding,
  required fields, exact known keys, duplicates and Unicode use shared Serde
  validation. All DTO timestamps use chronotime.Time.

The sample JSON is copied byte-for-byte from immutable source testdata. The
catalog fixture records every source definition; tests also assert CloudWatch
ID safety/uniqueness and the original Rust catalog/query/burst/range/resolve/
sample assertions. The source cache test belongs to the parent service layer
and is not claimed by these pure tests.

## Observed RED/GREEN evidence

Initial focused command failed compilation on undefined MetricDef/Namespace/
Catalog and other missing API symbols: `/tmp/otto-aws-metrics-initial-red.log`.
First production full race passed1.244s. Additional DTO regression first failed
on an accepted source-invalid empty Point, then passed after shared-schema
validation (`/tmp/otto-aws-metrics-dto-red.log`). Two further actual semantic REDs
found source u32 null acceptance and a summary pointer alias; both assertions
were preserved and fixed (`/tmp/otto-aws-metrics-null-period-red.log` and
`/tmp/otto-aws-metrics-summary-alias-red.log`).

Final command, exit0:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/aws/metrics -count=1
```

Passed1.258s,13 top-level tests (`/tmp/otto-aws-metrics-final-race.log`). This
verifies the pure leaf, not a live AWS request, account authorization, CLI/cache
integration or complete AWS migration. No real AWS/network/user profile,
manifest, parent AWS file, daemon, native build or original source was changed.
