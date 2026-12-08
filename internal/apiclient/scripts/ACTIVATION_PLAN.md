# Existing confined script worker: activation and saved execution plan

Historical discovery/approval plan below. Subsequent implementation and private
verification are tracked in `../SAVED_EXECUTION.md` and
`../saved-implementation-map.json`; the original source/gap inventory is retained.

Read-only investigation checkpoint. No shared Executor, daemon, main, UI,
manifest or runtime-selection edits are made by this plan. No Cargo rebuild,
worker/VM, native probe, provider or browser execution was performed. Root's
recorded results below already exist; worker inventory rehashed their files.
`activation-evidence.json` and `../saved-source-inventory.json` retain exact
artifact/report/source hashes and the scoped route/method gap ledger.

## Existing executable and proven scope

Retained `.cache/rust/sql-ast/debug/otto-sql-ast` is70212080 bytes, SHA256
`f9377a09df5f521170f4ca95d73ec0261599466eeb2ade830385b1f1f4fc5397`.
It is the actual artifact named in root's VM/process reports. Reuse it; do not
rebuild Cargo or create another language engine/process service. The executable
has a fresh `apiclient-script` branch before persistent SQL/regex initialization.
One stdin-to-EOF JSON ChildJob `{kind,code,ctx}` produces one ScriptOutcome and
exits. Fixed argv comes from existing NewConfined, never HTTP/job configuration.
Do not put a JS Context into the long-lived SQL/regex PID.

`support/sql-ast/src/apiclient_script.rs` SHA256
`df52efae093065e9aa14550910b184ddd14a3e635d729dd6d83f5c7069935a54`
matches `candidate-source-provenance.json`; source scripts.rs hash is182febc8…fcc753.
The extracted engine, prelude, whole functions, Context default/loader and limits
are source-shaped. Cargo pins Boa0.22.0 and libc0.2.191, with production serde_json
1.0.154 versus source oracle1.0.151. Complete53 differential outcomes passed
without normalizing that difference. Current main/Cargo include later unrelated
work: current source hashes are captured, but the initial candidate build log
is not falsely claimed as an exact whole-current-build attestation. Actual
artifact identity and full observed behavior remain the evidence for this binary.
No claim that another Go engine is equivalent is needed for this activation.

Root actual reports (full SHA/counts in JSON):

| Report | Actual established scope |
|---|---|
| script-source-oracle-full.json + build provenance |53 exact current-source outputs,160 source-locked versions/checksums/feature closure; installed-baseline output is not substituted |
| script-candidate-source-diff.jsonl |53 whole outcomes + enclosing test54PASS/0FAIL/0SKIP,2.610s |
| script-confined-kernel-and-source-final.jsonl |53 outcomes +six kernel cases +two enclosing tests61PASS,2.894s; actual outside-file/connect/fork/exec/scratch executable-map denial with positive controls |
| script-single-finite-memory-watchdog.log |Exactly one source512MiB exit86 observation, peak540131328B, independent abortfalse, reaped/next VM;45 successful mixed SQL/regex calls, no restart |
| script-real-mixed-stops.log |Actual10s wall, owner-injected crash, caller cancel and Close; same syntax PID,106 successful mixed probes;11.742s package |
| script-real-slots.log |Four lightweight actual VMs, fifth queued and cancelled without starting, kill/reap/slot release;1.444s |
| script-real-output-cap-corrected.log |Exact32MiB-1/at/+1 envelopes, retained outcomes/error assertions;17.598s |
| script-real-protocol-corruption.log |Actual request/vars corruption and inner stringify/schema failure;1.400s |
| script-owned-inspection-actual.log |Actual candidate excludes parent synthetic env marker/sentinel descriptor; positive observer control; joined before sole Wait;1.395s |
| script-owned-mach-corrected-actual-gate.log |Synthetic owned service positive nonce pings, confined lookup1100, send+receive-right teardown0, post-name lookup1102;1.204s |

Keep preceding real REDs (mmap gap, output fixture frame limit, Mach teardown,
low-memory frame limit) and their corrections. No OOM repetition is needed or
authorized merely to assemble a new combined report. Source4-slot/10s/32MiB,
512MiB/20ms watchdog, best-effort DATA512MiB+CPU15s and recursion/iteration policy
stay unchanged. Linux source exists but actual Darwin proof does not certify it.

## Actual production gap: source saved/step paths, not ad-hoc fields

Current ExecutorOptions contains only Guard; there is no Scripts member to wire.
Current ad-hoc ExecuteRequest is correctly script-free. Source ExecuteApiReq and
execute_service also have no script fields. Do not invent pre/post fields there.
Scripts come from persisted request `extras.scripts.pre/post` in source
engine/execute.rs `run_saved` and engine/steps.rs `run_step`. Their DTOs exist,
but Go saved execute/step/runtime implementations and four execution/cancel
route bindings remain absent; automation CRUD/report reads are not execution.
The NEW ledger inventories11 related source files/4574 lines and46 lexically
identified test functions; lexical assertion counts are not certification.

Use the actual same Executor/repository/secret store/guard/client pools/cookie
jars/raw-body cache/event bus. The source step/saved flows must reuse the send
primitive without blindly re-entering ExecuteFor: that would resolve environment
again and can undo the script's complete variable snapshot/deletions or perform
binding in the wrong place. Existing MergeStringVars already has source deletion
semantics and is reused. Actual source assertion regex matcher is the same
borrowed sqlast.Client, not Go regexp or an unavailable-worker false result.
No source usage-cost budget is invented; source run limits are dataset/request
bounds, per-send timeouts and actual script supervision.

## Proposed additive shared seams (root approval before editing)

- ExecutorOptions gains `Scripts *scripts.ConfinedRunner` and
  `Matcher sqlast.RegexMatcher`; Executor captures those borrowed capabilities.
  No generic success callback or unconfined Runner is accepted. Existing ad-hoc
  constructor/tests remain usable; nonempty saved scripts without a configured
  capability fail honestly. Production composition always supplies the actual
  confined runner and actual database.syntax matcher before enabling new routes.
- Daemon API helper receives trusted script worker path/temp configuration through
  a host option, resolved from the existing configured databaseWorkerPath rather
  than cmd/ottod or source daemon fallback. NewConfined validates canonical owned
  artifact/launcher and Darwin; unsupported platform fails this capability.
  Runtime owns one runner; Executor and new durable engine borrow it. Close
  durable producers, Executor accepted sends, then runner, before database/Store.
- Add one concrete AutomationEngine over the existing Executor; do not construct
  another HTTP client/secret repository/script supervisor. It owns admitted run
  cancellation/progress/workers and Close. NewHTTP receives it for actual durable
  start/sync/cancel routes. Existing read/CRUD routes keep existing implementation.
- Root mounts four missing routes plus actual source recovery. Source
  boot/recovery.rs47–50 treats API run recovery as CRITICAL before Goal/Workflow
  producers: existing RecoverInterruptedRuns marks running rows interrupted,
  preserves completed rows and exact no-replay warning. Errors prevent admission.
  No automatic replay/resume of uncertain requests is introduced.
- cmd/ottod direct `apiclient-script` remains a distinct internal compatibility
  gap. API calls select the existing confined helper directly, so fixing a
  diagnostic string is not engine activation. If root requires the historical
  command entry, add a separately reviewed early dispatch reusing this same
  ConfinedRunner/job codec before daemon bootstrap; no in-process JS, raw
  unsandboxed forwarding, second supervisor or Rust daemon proxy.

## Split implementation plan (source >3k lines)

Keep each concern in small NEW files; root coordination covers narrow existing
constructor/HTTP/daemon integration only. Preserve original source tests/assertion
identities before applying mappings; never weaken them for new runtime tests.

1. `script_values.go`, `saved_prepare.go`, `saved_finish.go`, `saved.go`: source
   extras/settings/GraphQL validation, string vars, whole-snapshot deletions;
   saved HTTP-only transport error; pre-script then mutated-method confirmation,
   human/new-host/secret-host binding AFTER mutation; auth/target substitution,
   shared send/cache/cookies; post errors become warnings, successful vars only;
   exact tests, secret scrubbing, shape/JWT/history/response snapshots. Preserve
   source saved timeout clamp1..60000 separately from ad-hoc timeout semantics.
2. `step_binding.go`, `step_prepare.go`, `step_result.go`, `extractions.go`:
   actual source StepSecretBinding.ForCaller, pinned/unpinned request workspace,
   extras+GraphQL/source unresolved placeholders; pre-script failed result with
   zero send; post-script failed result and rollback of its variable writes;
   assertions with real Rust matcher, extraction misses/header/status values,
   chained vars; all source false/unknown outcomes retained. Source SSH selection
   is first in step order. Existing API send still explicitly rejects SSH; this
   must be integrated with actual sshruntime/connection owner before claiming
   tunneled saved/step parity, never silently sending direct.
3. `automation_engine.go`, `automation_start.go`, `automation_progress.go`,
   `automation_retention.go`, new repository retention file: actual snapshot and
   env/request secret capture BEFORE spawning, max1000 executions/dataset1MiB,
   row reset/chaining, pinned requests, cancel-safe owned admission. Per completed
   step actual correlated history then durable append/counters, progress event,
   stop_on_failure; append failure interrupts honestly. Source50-step history
   retention +end pass, finished-only opt-in run retention0=keepall. Sync path
   waits a progress channel and uses source1s fallback ONLY after failed finalize;
   no repeated full-report100ms polling. Close/boot never replays uncertain sends.
4. NEW focused HTTP binding/route/serde tests and adapter files for saved execute,
   sync automation run, background start, cancel; retain actual auth→feature→
   extraction→workspace order,2MiB bound, HEAD/method rejection, IDOR and source
   unknown-field behavior. Additive dispatch change is root-approved separately.
5. Root-only end-to-end actual confined-script/owned HTTP and source SSH fixtures;
   use existing helper artifact, no Cargo rebuild. Same Executor is borrowed by
   Workflow api_run; verify no extra clients/runners and Close joins that borrower.

Private worker tests use actual SQLite/HTTP, pure captured Outcome application
and blank-script paths. They do not pretend those are actual VM execution.
Nonempty script/retarget tests use root opt-in actual NewConfined, never a fake
module alias/returning callback. Expected missing APIs stay overlay/.pending until
coherent. Existing ad-hoc/H2/source guards and original source cases remain gates.

## Remaining root-only activation gates/decisions

Existing effective watchdog/wall/cap/admission/env/FD/Mach/SQL-isolation evidence
is substantial; do not label it unexecuted just because early plan docs predate
those reports. Remaining direct CPU15s and ignored RLIMIT refusal observation are
unverified source best-effort sub-obligations; parent wall10s and actual watchdog
proof do not retroactively prove syscall return codes. They are not a reason to
relax existing protections or repeat OOM. Root decides whether a separate bounded
diagnostic/CPU run is necessary before activation; no production probe globals.

Supplemental actual-VM Function/constructor and module-loader-inside/outside-JOB
cases were proposed but are not in the frozen53 (which already contains no-host-
APIs, promise/async semantics). Stage these separately; absence of deferred log
must not be counted as a denied file read. Native positive-control file denial
is separate actual OS proof. Do not change Context/loader or drain jobs to make a
capability test appear successful.

New saved/step source-security integration is mandatory: actual pre-script target
retarget and mutated unsafe method cannot bypass human confirmation/secret-host
binding; variable unset survives replay; post throw does not persist new vars;
post test failures/warnings and source trace/history match; cancellation/Close
joins child before releasing borrowed state. Then root packaging must bind an
absolute owned helper artifact/signature and verify that this same selected
artifact is distributed without invoking a Rust compiler during app build.
Whole app build/RAM/CPU and every original per-assertion mapping remain separate
acceptance; no full nine-process or API-family certificate is claimed here.
