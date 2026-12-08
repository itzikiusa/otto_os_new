# Usage report primitives

Source: read-only `crates/otto-usage/src/{types.rs,engine.rs}` at revision
`1f2ef5417569cd885d4768c34f10deca770c4b6d`.

| File | SHA-256 |
| --- | --- |
| types.rs | 245f69926909d214bcf6f84406eda0daad2b1fd4d23bddf90aed8dc9dc70acd1 |
| engine.rs | 2108283b3ddb8c4a319773d280005435a88deadad1f12b6d3c27bc0367c3fcde |

This leaf contains the report, summary, session totals, model, attribution,
forecast and status DTOs, their strict source decoding/serialization, and pure
scope, SQL and rollup helpers. `TokenTotals` and `DailyModelUsage` alias the
ccusage leaf. Config, events, metrics, engine queries, cache, storage, budgets,
HTTP, process execution and tailer operation belong to other packages.

`testdata/generate_models.py` reads the pinned source, verifies its hash and
generates explicit Go DTO/schema code. Regenerate with Python, then format the
package with `GOMAXPROCS=2 dev/go fmt ./internal/usage/reportmodel`. The three SQL
goldens in testdata retain the source templates independently of production
builders; these helpers execute no queries and supply no authorization.

Source assertion mapping:

| Rust engine assertion | Go test |
| --- | --- |
| escapes_backslash_and_quote | TestSourceCHStringEscapesBackslashAndQuote |
| scope_filter_narrows_to_listed_sessions | TestSourceScopeNarrowsToListedSessions |
| model_rollups_group_by_model | TestSourceSQLGroupsByModelAndExactTemplates |
| monthly_rollup_groups_days_by_month | TestSourceMonthlyGroupsAndRoundsOnce |
| top_sessions_orders_and_caps_the_totals | TestSourceTopSessionsOrdersAndCaps |
| json_u64_accepts_quoted_integers | TestSourceJSONU64AndTypedValueDecodingPreserveMaterializedBits |
| summary_rollups_reaggregate_the_single_scan | TestSourceSummaryReaggregatesSingleScan |

Additional assertions cover required/default/null/skip fields, every remaining
DTO shape, enum wire forms, attribution aliases and duplicate precedence,
unsigned boundaries, release-mode wrapping rollups, stable ties, UTF-8 month
boundaries, negative zero and source JSON float bits/formatting. Source report
timestamps are strings: accepted strings are preserved without additional date
validation. Missing summary scope decodes as `all`; an explicitly empty scope
stays empty. SessionTotals model/last_active are never serialized.

Use `DecodeJSON[T]` directly for raw source DTO input. Standard Go
`json.Unmarshal` checks the entire JSON document before invoking a custom
unmarshaler, which can mask source early typed/duplicate errors. Raw float
numbers pass through shared source normalization once. `DecodeValue` and
`DecodeRows` instead preserve already materialized float bits. The generic
entrypoints accept this leaf's known DTO types; they are not arbitrary Go
struct decoders. Failed row decoding returns a core internal error and no
partial row slice.

The daemon's unified source dependency graph enables serde_json
`preserve_order` through otto-design (also documented there as supplied by
bson). Materialized production objects therefore require `OrderedObject`,
including recursively nested objects, to preserve multiple-error precedence.
`NewOrderedObject` applies Value's duplicate-key last-value/first-position
semantics and clones the outer entries. Plain Go maps remain supported with
deterministic lexical visitation but cannot represent source insertion order.
Raw JSON struct duplicate handling remains separate and rejects duplicates.

Verification: initial missing-API REDs were observed before implementation,
including the additive ordered-object API. Latest full leaf gate:

```
GOMAXPROCS=2 dev/go test -p 2 -race ./internal/usage/reportmodel
ok otto/internal/usage/reportmodel 1.237s
```

This is a package-level synthetic/source-assertion gate. It does not establish
live ClickHouse execution, complete usage-engine integration or HTTP readiness.
