# Usage query/report progress

This is scoped progress, not a full usage feature or source-assertion certification. Durable ingestion and the separate coordinator actual-engine proofs are recorded in PHASE_TWO.md. Full tailer orchestration is separately owned under tailer; platform sampling, installer and original-store compaction remain pending.

The engine now executes source dashboard and report queries against the real ClickHouse HTTP client. A missing engine produces source empty dashboard/report shapes; query failures propagate. Root summaries share the five-second, generation-keyed single-flight per-session scan; scoped summaries run two all-or-nothing queries. Summary grouped rows preserve source warning/drop behavior, while reports reject any malformed typed row. Report session caps remain1..1000, daily-model detail is optional, scopes quote literal IDs, and source pure rollups/pricing are reused. Provider/day/session/attribution/daily-model queries, bounded500-ID lifetime lookup, per-turn millisecond lower bounds, dominant-model forecasts, status counts/disk caching and explicit ccusage check orchestration are present.

Background budget admission preserves accepted journal/legacy spend barriers and the source125second legacy drain bound. Unavailable sinks, undelivered rows, failed flushes and scan failures return errors. Background scans do not stamp foreground idle time. The source's five-second memo is distinct from its day-bounded parked fallback; strict admission additionally requires matching usage generation. Ordinary background optional reads preserve their separate source fallback semantics.

Typed rows retain production serde_json Value insertion order through reportmodel.OrderedObject. The daemon enables preserve_order via otto-design, so plain Go map iteration cannot preserve multiple-invalid-field error precedence. The public MonitorSink still exposes ordinary maps; typed usage queries use ordered materialization. Number parsing occurs once before typed FromValue-style decoding. Raw event/journal decoding now directly invokes source incremental parsing, preserving duplicate-key errors before malformed duplicate values.

Observed private RED/GREEN evidence:

- /tmp/otto-usage-reports-red.log: Summary/Report/SessionTotals APIs undefined. The first candidate /tmp/otto-usage-reports-green.log failed compilation on invalid short-declaration selectors; corrected focused race passed1.335s in /tmp/otto-usage-reports-second.log.
- /tmp/otto-usage-report-maporder-red.log: malformed events preceding malformed day incorrectly reported the day error due lost map order. Ordered typed row decoding passes the unchanged assertion, focused race1.323s.
- /tmp/otto-usage-budget-totals-red.log: background/strict admission APIs undefined. Focused cache/spend/park/generation/day/idle tests race PASS1.433s.
- /tmp/otto-usage-queries-red.log: per-turn/ID/daily range/forecast APIs undefined; scoped race PASS1.293s.
- /tmp/otto-usage-status-red.log: Status/dirSize undefined, plus corrected fixture StoreMetric context argument. Source count/max-u64, owned tailer cause cloning, cached system.parts size and symlink-size fallback race PASS1.291s.
- /tmp/otto-usage-ccusage-host-red.log: ccusage orchestration/provider/day APIs undefined. Source read-before-npx-discovery and local-date clamp tests race PASS1.298s. No real npx/AWS/ClickHouse command ran in these tests.
- /tmp/otto-usage-event-rawdecode-red.log: direct DecodeEvent/DecodeDurableEvent undefined; model/journal race PASS1.242s/1.322s with raw duplicate-before-malformed-tail assertions.
- /tmp/otto-usage-agy-read-red.log and /tmp/otto-usage-agy-discover-red.log: reader/discovery APIs undefined. Private provider SQLite snapshot tests compare six incremental revised batches against one full read, reset recreated marks, preserve original DB bytes, require source SQLite types and deduplicate extra-first discovery with WAL fingerprints. Full tailer primitive race PASS1.332s before ownership handoff. These do not prove the full attribution/restart/watch driver.

Latest frozen worker command:

```
OTTO_USAGE_TEST_CLICKHOUSE= GOMAXPROCS=2 dev/go test -p 2 -race ./internal/usage ./internal/usage/model ./internal/usage/journal ./internal/usage/reportmodel ./internal/usage/ccusage ./internal/usage/budgetdedup
```

/tmp/otto-usage-reports-phase3-full.log: usage2.104s, journal1.205s, ccusage1.828s; model/reportmodel/budgetdedup cached, exit0. The explicit coordinator-only TestCoordinatorRealClickHouseReportsPhaseThree was compiled and skipped by the worker. It proposes a fresh real-store gate for reports/attribution/forecast/parked-budget delivery/status; no actual phase-three native result is claimed here yet.

Coordinator phase-three actual-engine result: TestCoordinatorRealClickHouseReportsPhaseThree PASS2.44s, package race3.718s, exit0, using existing official ClickHouse26.7.1.237 with canonical private HOME/TMP and fresh t.TempDir. Root's reports/local/usage-phase-three-real-engine.log records actual durable spend, summary/scoped report, attribution, per-session lookup, dominant-model pricing, parked budget fallback, accepted additional spend waking/delivering before admission, and status counts/disk. The initial wrapper rejected a /var symlink before Go; canonical resolution corrected only the harness. This does not prove tailer/watch/sampler/installer/daemon composition or complete usage parity.
