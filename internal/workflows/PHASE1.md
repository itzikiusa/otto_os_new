# Workflows Phase 1 checkpoint

Historical Phase 1 snapshot; see `PHASE2.md` for the later bounded persisted-driver checkpoint.

This package currently provides pure workflow semantics and the real best-effort run-context file helper. It does not run a workflow, schedule work, persist workflow state, emit events, expose HTTP, or replace a real host adapter.

Verified command:

```
GOMAXPROCS=2 dev/go test -p 2 -race -json ./internal/workflows ./internal/expr ./internal/cadence -count=1
```

Retained output: `testdata/phase1-pure-race.jsonl`. Actual package passes: workflows 3.274 s, expr 1.302 s, cadence 1.417 s. These are package race-test execution times, not a full app build/performance measurement. The wrapper reported a preserved unrecognized legacy scratch directory; it did not delete or bypass it.

`testdata/phase1-coverage.json` pins the immutable inventory, implementation bytes and command evidence, and retains all 389 source case entries (297 Rust, 92 TypeScript) and 1,268 assertion sites. Exact per-assertion equivalence remains pending. Related grouped tests are candidate links, not completed source case claims. No inventory input statuses were rewritten.

## Physical APIs

- Original-byte wire parsers: `ParseGraph`, `ParseNode`, `ParseEdge`, `ParseRetryPolicy`; Create/Update/Run/RetryNode/Generate/FromTemplate/Restore/ConvertTask/Validate/CreateTrigger/UpdateTrigger/Approval request parsers and `ParseRunScope`. Shared serdejson performs source ordered type checks, unsigned errors, positional/default behavior, Value normalization and nested schemas before host decoding.
- Graph ordering/reachability/scope, branch poison/skip decisions, input assembly, validation and retry policy/classification/backoff. No generic node executor exists.
- Source literal 26-kind catalog and eight templates; optional schema omission and complete serialized template bytes are compared to actual Rust capture.
- Pure chat structured/run/control grammars, exact reusable guide literals, Jira/branch rescue, thread matching and stable candidates. Binding candidates do not authorize a workspace; the future caller must check the owning workflow workspace before starting any candidate.
- Pure restart classifier/settlement. Run policy, two-attempt cap, DB loading/adoption, cancellation and replay side effects remain future service responsibilities.
- `RunContextFiles`: private run directory creation, best-effort named files, current authoritative repo registry reload/merge, winning-attempt handoff preservation, capped raw output, adopted handoff/final deliverable, numeric step order and preamble. Filesystem tests use only temporary directories. Names/run IDs must come from the trusted engine convention, as in source; this helper is not an HTTP arbitrary-file API.
- `internal/expr`: bounded source grammar, exact typed Value comparisons, Unicode case conversion and source rendering/coercion, verified against 133 actual source operations plus direct limit cases.
- `internal/cadence`: source five-field Vixie parser and cursor/once/daily/weekly/interval/DST behavior, verified against 587 actual source operations. Rust chrono-tz 0.10.4 and the Go host IANA database may differ beyond the captured instants. Cron huge-step source debug-overflow behavior is not claimed verified.

## Oracle provenance

The coordinator compiled the code-only copied pure source harnesses in the shared Rust oracle target. Workflow output SHA256: `c5e6aced4af0ac8c3371317769499a26cdbf92156f63774ea62a5c9cb7e84306`; cadence output SHA256: `339e01caa7781ab6f532dfce05b4840303f2408b24eb2144850c532a8f4e627f`. Full original source and byte-range hashes are in each testdata provenance file. The initial cadence capture stopped after 559 rows because harness RFC parsing rejected an extended-year fixture; the harness now falls back to chrono's actual serde instant decoder. All 587 inputs remain. Initial partial output/stderr are retained under `reports/local/cadence-oracle-initial-*`; this was a harness correction, not a source behavior fix.

## Remaining before full parity

Stored/output DTOs have typed fields and source serialization, but complete Deserialize defaults/chrono diagnostics for every DTO are not yet implemented. SQLite stores/versions/triggers/progress, actual runtime lifecycle/recovery, complete node families, host adapters, concurrency/admission/cancellation boundaries, event/scheduler/chat runtime and every HTTP/UI assertion remain pending. Context prepare/provider lookups are not implemented by the pure file helper.

Phase 2 requires coordinator constructor review. The proposed next slice is concrete state stores over the existing state database plus a driver that actually executes only the source pure utility nodes; unsupported kinds must be explicit errors until their actual hosts exist. A pure-node driver must not be mounted as a full workflow runtime. The original detailed service proposal remains in `docs/plans/workflows-port.md`; no constructor has been silently frozen or daemon route registered.
