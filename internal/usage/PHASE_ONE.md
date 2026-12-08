# Embedded usage store: phase-one evidence

This is the real shared HTTP store and managed-child foundation, not complete otto-usage parity. The approved source/default configuration is enabled=true, retention180days, metrics interval60seconds; malformed/incomplete settings reset the entire configuration. Existing pricing and server XML assets are reused unchanged. Source snapshot and full remaining inventory are in PLAN.md and SOURCE_INVENTORY.json.

## Frozen host API

```go
engine := usage.StartEngine(ctx, config, ownedUsageDirectory, usage.EngineOptions{})
err := engine.WaitReady(ctx)
engine.Available() bool
engine.Exec(ctx, sql) error
engine.InsertNDJSON(ctx, table, ndjson) error
engine.QueryRows(ctx, sql) ([]any, error)
engine.Close() error
```

The four sink methods directly satisfy K8s MonitorSink structurally; there is no K8s dependency or cycle. The constructor starts initialization asynchronously; core schema must succeed before Available=true. Disabled/missing-binary/failed-init raw calls return Upstream("usage engine offline"). Raw inserts flag a dead child for serialized self-heal without replaying that uncertain insert. Root must drain host requests and call Close; parent context cancellation stops engine background tasks. Close cancels owned HTTP operations, stops/reaps the child, and joins initializer/heal/idle loops. No daemon composition was edited.

EngineOptions supplies explicit Locate, ClickHouseOptions, IdleCheck/IdleAfter seams. Empty options use source discovery and real OS child launch. Tests always inject private peers or an explicitly created private child, except the separately gated coordinator test below. Reinit stops the old server before starting its replacement. The source raw/telemetry distinction is retained: TelemetryClickHouse returns recovering for a dead child, while raw query/DDL preserve the direct failure.

ClickHouse exposes foreground/background endpoint leases, idempotent Close, PID, ServerAlive (parked intentionally counts alive), Stats, QueryBatch, Version, background query/insert, and MaybePark. Foreground requests stamp last-use on completion; background work never stamps and only wakes explicitly. Idle admission and in-flight marks use one mutex, so park cannot interrupt an admitted query or exporter. QueryBatch is concurrent/ordered/all-or-nothing. POST settings/timeouts, complete-body Exec errors, query summary accounting, strict JSONEachRow strings/numbers, exact percent encoding, insert .text().unwrap_or_default behavior, and source DDL-only comment/split behavior are preserved.

OSStarter uses loopback allocated HTTP port, server --config-file, CLICKHOUSE_WATCHDOG_ENABLE=0, three bounded startup/ping attempts, and TERM6seconds/KILL/reap child ownership. Configuration preserves the existing capped/quiet XML. Old local metadata synthesis is additive, existing metadata remains intact, and status-file reclaim requires matching PID command containing both clickhouse and the selected data directory. No installed profile was read or adopted by the worker.

Schema initialization includes workref additions, durable ReplacingMergeTree + FINAL union view, TTL drift checks avoiding materialize rewrites, monthly partition upgrade with verified equal row counts before exchange, and parts-lifetime tuning. Core create failure stops the child; source additive/drift errors remain nonfatal. Journal delivery, buffered event/metrics writers, tailer, reports/budgets/status/admin, compaction, ccusage and sampler remain later phases and are not claimed here.

## Observed worker gates

- Initial source-contract tests before production: `GOMAXPROCS=2 dev/go test -p 2 ./internal/usage` compile RED (undefined Config/Process/ClickHouse/schema/Engine APIs), log `/tmp/otto-usage-phase1-red.log`.
- Initial first implementation exposed a real configuration typed-nil interface bug; `/tmp/otto-usage-phase1-first-green.log` is a FAIL and preserved. Corrected without weakening the assertion.
- Separate Version API RED: `/tmp/otto-usage-version-red.log` undefined Version, followed by query/fallback implementation.
- Ownership regression RED: `/tmp/otto-usage-config-ownership-red.log`, constructor retained caller's mutable path pointer. Corrected with owned configuration clones.
- Final `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/usage/...`: usage PASS1.770s; existing pricing PASS(cached), log `/tmp/otto-usage-phase1-frozen-race.log`.
- Private child gate executes only this Go test executable via a generated fixture script: actual ping, query, TERM/reap/ESRCH verification and escaped temporary config directory. No real ClickHouse/native binary/download/cloud/user profile operation was run.
- Formatting via project wrapper and git diff --check passed. Real coordinator test is explicitly skipped without its binary environment variable; this skip is not native-engine verification.

## Coordinator-only isolated real-engine gate

The worker authored but did not invoke real ClickHouse. Use an already available, explicitly selected executable; no discovery, download or existing profile is used. All data is a fresh t.TempDir and the test shuts its owned child down:

```sh
OTTO_USAGE_TEST_CLICKHOUSE=/explicit/existing/clickhouse GOMAXPROCS=2 dev/go test -p 2 -race ./internal/usage -run '^TestCoordinatorRealClickHousePhaseOne$' -count=1 -v
```

It checks actual schema readiness, UInt64 max insert/query roundtrip, exporter lease vs park, parked background refusal, foreground wake with durable source schema, and shutdown. This one gate does not replace the13 full source e2e cases or final idle memory/load measurements. Native source/data adoption, installer/download, live user state and whole-feature acceptance remain coordinator-owned and unverified here.

Coordinator subsequently executed the gated test against the existing official ClickHouse26.7.1.237 binary, using its fresh temporary profile: TestCoordinatorRealClickHousePhaseOne PASS2.30s; package PASS3.569s, exit0, no skips/races. This is actual phase-one engine/schema/UInt64max/lease/park/wake/join proof. It does not establish the remaining writer/journal/tailer/report/sampler cases or adoption/performance limits.
