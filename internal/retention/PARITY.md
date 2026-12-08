# Neutral SQLite retention

`retention.New(store)` borrows the actual selected `state.Store` and is inert. `Prune(ctx, policy)` performs one explicitly requested retention pass. It never discovers a profile, starts a task, closes its borrowed Store or enables run-history pruning. No HTTP endpoint or daemon scheduler is registered by this package.

The public seam is `DefaultPolicy() Policy`, `FromSetting(json.RawMessage) Policy`, `Policy.Clamped() Policy`, `New(*state.Store) *Repo`, `Repo.UsesStore`, `Repo.Prune(context.Context, Policy) (Report,error)`, `Report.Total()` and `RunHistoryReport.Total()`. Source-shaped RetentionPolicy/RetentionReport/RetentionRepo aliases retain the same actual types. SettingKey is `data_retention`. Settings parsing validates the complete source Value before typed policy dispatch, collapses object duplicate keys as Value does, uses exact case and i64/bool types, merges field defaults, and defaults the entire policy when malformed. Direct Policy JSON decoding uses the shared source Serde parser.

## Source behavior

Pinned source revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`: `crates/otto-state/src/retention.rs` and `retention/runs.rs`. Constructor, public constants, every Policy field/default/floor, aggregate report and every source prune path are ported. Existing append-only migrations are reused unchanged. `source-assertions.json` records all12 source test cases and53 individual assertion macros with verbatim expressions, exact source/Go coordinates and hashes; ordinary private SQLite tests exercise their mapped behavior. Count/reference integrity is inventory evidence, not independent semantic certification.

- All enabled-pass cutoff windows are validated before the first mutation, including the disabled run-history window value. The shared lossless Chrono duration/range/SQL RFC3339 formatter preserves source cutoff behavior and exact overflow error. A disabled master switch returns zero before any database or range operation.
- Each delete statement has a1,000-row bound and its own short write transaction. A complete batch yields25ms, cancellable without holding the write transaction. Candidate lists and boundary queries use the reader pool; the work-event timestamp index is explicitly selected.
- Active work items retain their newest configured N and all rows tied at the timestamp boundary; idle items lose that protection. MCP/audit windows, terminal-or-orphan review artifacts, read/unread notice windows followed by newest-row cap, and opt-in per-room rowid caps match the source. Room candidates use denormalized message_count and are recounted after trimming; the source no-GROUP-BY assertion observes the actual helper statements through a private observation seam that never replaces execution.
- Run history is off by default and floors positive values at14days. Only source-terminal, old Run-with-Otto rows without direct or indirect Proof references are selected. Explicit event deletion follows actual returned deleted IDs; when FK cascades already removed events the report correctly counts zero explicit event deletes.
- Old terminal Swarm runs roll into lifetime count/spend in the same transaction as deletion. The shared `internal/swarmrules.NotUnstartedScheduledStop` literal is used by both retention and actual Swarm admission/spend; only the exact sessionless scheduled-stop marker is refunded. SQL NULL errors, other errors and sessioned runs still spend the lifetime cap. Failed deletion rolls back the preceding rollup. No simulated rollup SQL is used by the consuming Swarm source cases.
- Swarm messages age out under the same opt-in run window. Finished Goal loops retain every latest-index iteration while earlier iterations are pruned; live/young loops are untouched.

The source rechecks terminal status inside each run deletion transaction, but does not recheck every reader-side cutoff/Proof predicate under the write lock; this port preserves that exact source behavior. Timestamp comparisons use the source stored TEXT ordering, without rewriting existing timestamps or adding new eligibility guards. A later error can leave earlier independently committed batches applied; errors do not claim a whole-pass rollback or publish a successful report.

## Verification

All tests open fresh temporary SQLite files; the source cases disable foreign keys on their own fixture connection to match Rust's original mem_pool. The supplemental cascade case enables actual FK enforcement. No original/user profile is opened or pruned.

- Missing public APIs observed RED: `/tmp/otto-retention-missing-api-red.log`; pending test plus overlay kept the shared graph coherent.
- First source-case/type/overflow race PASS4.176s: `/tmp/otto-retention-first-green-attempt.log`.
- Missing private SQL observation seam observed RED before implementing the source room-statement obligation: `/tmp/otto-retention-observer-red.log`.
- A supplemental rollback fixture initially used40-day rows with a90-day window, so no candidate was selected; its explicit window was corrected to14days, retaining every rollback/count assertion. Full behavioral replay then passed4.759s (`/tmp/otto-retention-full-closure-2.log`). No source assertion was weakened.
- Manifest reader initially omitted its own end_line JSON tag; its integrity test caught coordinates0 and was corrected without changing mapped expressions or production behavior.
- Final ordinary-package19tests race PASS4.884s, shared rules1.128s, exit0: `/tmp/otto-retention-final-race-2.log`, command `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/retention ./internal/swarmrules -count=1`.
- Swarm owner separately observed both original lifetime-cap vectors against this real repository: focused race1.659s, `/tmp/otto-swarm-retention-real-source.log`; that is owner-reported consuming evidence, not an independent review by this author.

## Explicit boot obligations

Rust `otto-server/src/boot/tasks.rs:388` runs an immediate pass and then hourly, rereads Settings each pass, and separately purges expired auth credentials, runs SQLite maintenance and performs further host cleanup. This repository supplies only the actual retention DAO/policy slice. A separately owned, typed daemon lifetime must decide activation, reread policy, cancel/join passes and compose auth/maintenance with the actual services before any scheduler can be claimed. No automatic hourly job, validation-snapshot activation, imported profile pruning, native action, CLI or process execution is introduced here. Design Hall/API-client-specific retention implementations remain separate and unchanged.
