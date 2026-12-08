# Neutral Agent Swarm persistence

The pinned source is revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-state/src/swarm.rs` (SHA256
`19d4011f60b6615bd3fa0596a5cd4e3268b3e1753d7d2536474f0a208b629fb5`).
The package implements all **87 public async repository methods** and the pure
schedule merge helper. It borrows the actual selected `state.Store` and existing
migrations. The original four Mission-projector read signatures and their tests
remain. Runtime, authorization, agents, providers and HTTP belong to other layers.

The concrete surface covers swarm budgets/lifecycle; agents and cursor-preserving
schedule edits; project/story uniqueness and first-writer linking; task claims,
status comparisons, attempts, dependency readiness, children and prompt provenance;
run admission/capacity/lifetime budgets, scheduled admission and cursor release;
full/lite/filter/status/projection reads; result-routing checkpoints and restart
recovery; board messages; goals and standing-template replacement with atomic
editor stamps; and channel triggers. Nullable patches distinguish unchanged,
SQL NULL and JSON null. JSON uses shared ordered Value materialization; timestamp
rows preserve source Chrono/leap identity. The shared `internal/swarmrules` leaf
keeps the exact never-started scheduled-stop predicate common with retention.

Reservation uses one real SQLite gated INSERT. Scheduled cursor advancement and
run reservation share BEGIN IMMEDIATE and rollback on stale schedules. Source
read-modify-write operations remain separate where the original is separate;
result/status comparisons retain their SQL guards. Delete cascade transactions
and goal/editor transactions roll back on actual SQLite failure. Project board
clear removes task goals/tasks/messages and preserves project goals and run
history; deleting a swarm removes its source-owned descendants. Store admission
honors cancellation, and the package starts no background task.

Tests were staged before their missing APIs. Actual REDs are retained in `/tmp`
(`otto-swarm-{models,inline-fields,mutations,tasks,runs,recovery,goals}-red.log` and
`otto-swarmrules-red.log`). The schedule-column and nil-error faults exposed while
building the real row paths were corrected. A stale-schedule regression then
exposed transaction error projection swallowing the internal rollback sentinel;
that retained RED was fixed without changing the source None/rollback behavior.
The final frozen-snapshot scoped command was:

```
GOMAXPROCS=2 dev/go test -p 2 -race -count=1 -json ./internal/swarmrules ./internal/swarmrepo
```

It passed `swarmrules` in **1.236 s** and `swarmrepo` in **11.721 s**.
Durable raw report: `docs/progress/reports/swarm-persistence-full-source-race.jsonl`.
Fixtures use only private migrated SQLite/files and Go concurrency; no agent,
native process, CLI, source repository, user profile, HOME or external service
was executed. The two original retention-dependent cases now invoke the actual
neutral `retention.New(store).Prune` implementation: the release marker refunds
lifetime capacity through prune, and a real session or SQL NULL/other error
continues spending capacity after the retention rollup. No prune is simulated.

`source-inventory.json` pins all 87 method implementations and **34 original
repository cases / 171 assertion macro sites**, including exact original
assertion text/hash and concrete Go predicate line/hash. All 171 are author
reconciled; there are zero independent certifications. Loops and compound
comparisons explicitly share references where they execute the original
vectors or jointly check the original fields. The twelve smaller original
cases also embed their precise source assertion line in `sourcePredicate`.
The initial four-reader gate remains historically observed at 2.075 s.
Independent full repository review and Swarm runtime/HTTP remain separate;
no whole Swarm feature certification is claimed.

## Numeric Value review correction

The independent review in `docs/reviews/swarm-persistence-review.md` exposed one
source defect class with seven actual failing predicates: unrelated writes to
six JSON row domains parsed a selected Value a second time, and a selected agent
schedule could fail comparison against its unchanged stored schedule. The pinned
Rust number oracle demonstrates the difference: input
`8.016964310355091e-172` materializes once as `8.016964310355092e-172`; the repeated
input parser incorrectly advanced it again to `8.016964310355093e-172`.

The repair preserves the operation's materialization boundary. Missing JSON
patches retain the row's already canonical serialization. Fresh patch bytes and
stored DB input still use the source decoder once. Schedule merge output writes
directly; current/seen schedule projections use the approved trusted
`orderedjson.DecodeMaterialized` observer, which shares the existing ordered
walker and reconstructs canonical f64 bits/integer kinds without calling the
source approximate number parser again. External input acceptance still uses
`orderedjson.Decode`. There is no hidden global byte-identity table, cache,
epsilon, discarded assertion or changed source oracle. Public DTO/method APIs
remain unchanged; HTTP/Serde wire-byte certification remains a separate boundary.

The original seven assertions were reproduced unchanged in the owner gate
(`/tmp/otto-swarm-seven-author-red.log`, 1.820 s), then passed at 2.787 s.
Fresh-patch, selected/merged schedule cursor, guarded-run, numeric kind/u64/order
and actual pinned source-Value observer controls were added. The final package
race report is `docs/progress/reports/swarm-numeric-materialization-fixed-race.jsonl`:
`orderedjson` 1.153 s, `swarmrules` 1.241 s, `swarmrepo` 17.531 s; 84 passing test
events, zero failures/skips. The owner also replayed the reviewer's original
immutable seven predicates plus four transaction/CAS controls: PASS 3.722 s,
`docs/progress/reports/swarm-numeric-immutable-overlay-recheck.log`. That separate
overlay blanks only duplicate permanent test declarations; the original `/tmp`
review files/assertions remain unchanged. Independent closure replay is pending.

The independent reviewer subsequently replayed the original unchanged seven
numeric predicates plus four transactional controls: PASS race **3.335 s**, exit0,
`/tmp/otto-swarm-numeric-independent-recheck.log`. The finding is independently
closed within the approved fresh-versus-selected boundary; the review receipt
remains `docs/reviews/swarm-persistence-review.md`.

## Explicit transformed-config boundary

A dependent source-faithful preset operation clones and transforms selected
configuration, so it already owns a materialized Value. The additive
`UpdateSwarmMaterializedConfig(ctx,id,patch)` entry point validates/observes only
present Config with `DecodeMaterialized`, then uses the common existing update
SQL. It does not reinterpret any other field. The original 87 source-shaped
fresh-input methods retain their signatures and semantics. Malformed trusted
Config fails before any name/budget update lands. The preset service owner uses
this entry point only for the selected config clone and preserves insertion
order with the shared ordered object rather than sorting through a Go map.

The missing-API RED is `/tmp/otto-swarm-trusted-config-red.log`; focused race
GREEN **1.734 s**. Controls verify materialized f64/u64/negative-zero/order,
unchanged scalar and nullable-budget patch behavior, explicit fresh-input API
behavior, and rejection before unrelated field writes. The final own-scope
regression report `docs/progress/reports/swarm-trusted-config-regression-race.jsonl`
passed orderedjson **1.158 s**, swarmrules **1.118 s**, swarmrepo **14.483 s**:
86 passing test events, zero failures/skips. Original source assertion references
were revalidated after this additive entry point. The service owner's original
two dependent regressions await that owner's replay at this receipt; no runtime,
HTTP or serializer certification is inferred here.

## Explicit captured-verifier fields

The actual dependent verifier fixture reproduced both additional boundaries:
source `Verdict::parse` captures `findings: Vec<Value>` once, then `to_json` and
board metadata clone those already captured Values. Passing their serialization
through the fresh `UpdateGoal`/`CreateMessage` APIs advanced the pinned finding
number from .092 to .093. The source path is
`crates/otto-swarm/src/runtime/verify.rs:32–94`; the owner's immutable semantic
RED is `/tmp/otto-swarm-verdict-materialized-red.log` (0.769 s). It captures the
actual Go source port's ParseVerdict output and checks raw private SQLite bytes,
numeric kinds/negative zero/wide u64 and insertion order.

The additive `UpdateGoalMaterializedVerdict(ctx,id,patch)` and
`CreateMessageMaterializedMeta(ctx,message)` adapters observe only those named
JSON fields using the same strict trusted observer. The original fresh APIs and
all other fields remain unchanged. Common private operation implementations keep
editor provenance in the same goal transaction, preserve absent/SQL-NULL/JSON-null
verdict patches and preserve message workspace/addressing/insertion behavior.
The numeric data in this source Verdict is arbitrary nested Findings Value;
other Verdict fields are bool/string/optional string. Goal target/block numbers
remain typed SQLite f64 fields and are not reinterpreted by these adapters.

The missing-API overlay RED is `/tmp/otto-swarm-verifier-adapters-red.log`;
focused repository race passed **1.683 s**. Actual private tests check captured
numeric bits/kinds/order, goal provenance and tri-state nulls, unchanged scalar
patches and all message addressing, malformed-projection failure before any
unrelated update/insert, and the original fresh-input API's separate behavior.
The dependent owner switches only the two typed callsites and preserves all
original semantic predicates. That owner's replay remains separate from this
repository receipt. No generic raw bypass, global identity cache, epsilon,
source-oracle edit or new external-input exemption was introduced.

Final own-scope regression:
`docs/progress/reports/swarm-verifier-materialized-adapters-race.jsonl`,
`GOMAXPROCS=2 dev/go test -p 2 -race -count=1 -json ./internal/swarmrepo`;
PASS **16.707 s**, zero failed/skipped events. Original 171 assertion reference
lines/text/hashes were revalidated after these additive wrappers. The immutable
87 source-shaped method signatures remain intact; three explicit typed
materialized-field adapters are additional port boundaries, not new source
repository methods or whole runtime/HTTP certification.

Dependent replay subsequently passed **1.714 s**, exit0:
`docs/progress/reports/swarm-verifier-dependent-materialization-green.log`.
The service owner retained the original ParseVerdict→raw-SQL assertions and
changed only the two typed repository callsites to the approved adapters. This
closes the reproduced dependent numeric predicates at the author boundary;
independent runtime/HTTP review remains separate.
