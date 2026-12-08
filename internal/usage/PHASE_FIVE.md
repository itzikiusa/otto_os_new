# Explicit host runtime and HTTP composition

Source revision: 1f2ef5417569cd885d4768c34f10deca770c4b6d. HOST_PLAN.md was coordinator-approved before production changes. This phase composes the existing actual repositories, Engine journal/sidecar, transcript tailer, session manager, event bus and real budget service. It does not mount daemon routes or activate any installed/copied profile.

## Owned lifetime

StartTailer starts against the Engine's existing data directory and journal, with actual SessionsRepo attribution and generation. It starts even while usage is unavailable/disabled. Reinit replaces the sidecar while retaining this one tailer/checkpoint. Duplicate/closing starts refuse. Engine.Close fences new starts, stops/joins runtime workers, closes/joins tailer including final checkpoint, then drains durable/legacy/metrics delivery and closes sidecar/journal. SQLite must outlive this sequence; borrowers such as K8s/telemetry must stop before it.

StartRuntime requires the real manager/events/budgets. Its source recorder caches provider lookups only on success and evicts removal/exited/archive events. The persistent sampler waits3 seconds, reuses one sampler, checks actual live sessions/interest/availability, retains parked refusal and emits UsageMetricsTick following stores. The actual budget service consumes only these ticks; unavailable scans are not stamped, unchanged stamps skip work, enforcement-off clears crossings, and recovery/exceeded events retain source fields. CanonicalJSON is used directly for config fingerprints; standard json.Marshal would change escaping.

The host explicitly supplies transcript roots. The package does not select an installed user profile or autostart through import/handler construction. Normal production boot must explicitly call StartRuntime after the separately owned migration-validation activation check. Native watcher/sampler defaults are real; worker tests select injected private equivalents.

## Observed tests

- Undefined StartTailer RED preceded implementation. TestOwnedTailerSameJournalAcrossReinitParkAndRestart verifies actual SessionsRepo attribution, original durable IDs, exact event dimensions/tokens/model/time/cost, byte-offset checkpoints, parked acceptance/no-wake, disable/re-enable behavior and one retained watcher across reinit. Fresh-engine restart does not rebill old bytes. Strengthened race:9.584s, /tmp/otto-usage-tailer-host-final.log.
- Undefined LoadHostConfig RED preceded implementation. Startup settings error versus whole-default fallback cases passed race1.493s, /tmp/otto-usage-host-config-green.log.
- Undefined TrailToUsage and Runtime APIs RED preceded production. Provider cache/retry/eviction and persistent sampler/interest/park/join tests passed race1.908s, /tmp/otto-usage-runtime-host-first.log. Real-budget event retry/dedup/recovery private test passed race1.682s, /tmp/otto-usage-runtime-budget-events.log.
- New usagehttp undefined APIs RED preceded implementation. Original two source route tests and all14paths/15bindings are present; real private repositories/manager tokens and private ClickHouse HTTP peers verify source route behavior. Scoped HTTP race4.474s, /tmp/otto-usage-http-complete.log. Subsequent exact combined family gate is recorded below after completion. The source-float, string escaping, HEAD-body and opaque-header regressions each failed before their corrections.

HOST_SOURCE_ASSERTIONS.json maps the original route assertions and additional host/runtime fixture cases without claiming all crate assertions are certified. Leaf source maps remain under budget, reportmodel, tailer, sampler, ccusage and budgetdedup. Private HTTP peer fixtures prove protocol/composition behavior, not native engine correctness.

The coordinator's earlier separate actual proofs remain: official ClickHouse phase-one/two/three maintenance recheck package race7.272s; real Darwin sampler0.40s/package1.633s; private native FSEvents0.52s/package1.780s. None implies this new host runtime or HTTP handler was exercised against the actual native engine. That combined coordinator gate and independent review remain separate work.

Final complete portable command (no actual native/engine execution):

```
OTTO_USAGE_TEST_CLICKHOUSE= GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,usage_sampler_fixture,otto_no_fsevents ./internal/usage/... ./internal/usagehttp
```

/tmp/otto-usage-host-http-family.log: exit0; usage11.723s, budget1.959s, budgetdedup1.241s, ccusage2.367s, journal1.332s, model1.256s, pricing1.233s, reportmodel1.249s, sampler1.238s, tailer2.530s, usagehttp4.234s. This includes the finalized host runtime, current shared budget float correction, all source route vectors and added private protocol cases. Earlier importcfg failure is retained as infrastructure evidence; the stable replay succeeded without deleting or bypassing cache. This is the frozen handoff for separate independent review and a proposed coordinator-only actual Engine/tailer host lifecycle gate.

Independent-review follow-up: captured path extraction initially returned404 for `/sessions/%FF/usage`. The permanent TestSourceCapturedPathDecodeOrderAndHEAD reproduced the failure before the narrow HTTP correction. Route matching now retains escaped segment boundaries, authorization runs before extraction, and captured id/wid values are percent-decoded then UTF-8-validated before query or handler lookups. Encoded slashes remain part of an ID; invalid UTF-8 returns the exact source400 message and HEAD stays bodyless. /tmp/otto-usage-http-path-red.log and /tmp/otto-usage-http-path-green.log retain RED and full HTTP race4.789s.

Final same-command portable replay after that fix: /tmp/otto-usage-host-http-path-final.log exit0, usage11.537s, budget1.919s, ccusage2.492s, journal1.333s, tailer2.407s, usagehttp4.433s; other leaves cached. New coordinator-only runtime real-engine test compiles in this graph but skips without explicit OTTO_USAGE_TEST_CLICKHOUSE. No actual native/ClickHouse execution is inferred. Source/host production is frozen again; DAEMON_COMPOSITION_PLAN.md is the read-only mounting/lifecycle/admission/guard/UI handoff. The handler's supplied host guard remains mandatory; standalone fixtures are not proof of mounted global credential branches.

Coordinator later reported the opt-in actual Runtime/tailer/native/ClickHouse gate passing5.713s. That execution preceded acceptance_gates' strengthened assertion retaining the original durable event ID across Reinit. A rerun of that strengthened version was still pending at this checkpoint; neither the portable tests nor the new daemon code-only composition test substitute for it. The daemon composition module's independent actual mounted UI/native gate remains separately owned.
