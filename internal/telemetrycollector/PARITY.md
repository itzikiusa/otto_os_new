# Bounded telemetry collector core

This package is an authored core milestone against source revision
`1f2ef5417569cd885d4768c34f10deca770c4b6d`. It implements the instrumentation
leaf's genuine `SpanSink`, source queue4096/batch512/point4096/log256 limits,
consent revisions and stale-sample fencing, per-minute per-process maxima,
flush decisions, source OTLP JSON, exporter-counter parsing and drain settlement,
owned schema/query SQL, deterministic self-time ranking and shared-trace collapse.
No callback manufactures readiness or collector delivery.

`New(engine *usage.Engine, dataDir string, config telemetry.Config)` borrows the
actual usage engine and validates configuration. It stores the telemetry path;
it creates no directory, process, worker, installation or native sampler. The
later source-compatible startup layer must still perform invalid-config fallback,
recovery, persisted schedule/suggestion loading and real workers. `Configure`
changes consent/revision and cancels owned in-flight transport; disabled consent
clears source buffers. `Close(ctx)` fences admission, cancels transport and joins
all its owned jobs before the final clear. A failed timed join remains an error;
a later Close can finish. The host must close this service before its usage engine.

Usage owner confirmed `Engine.TelemetryClickHouse() (*ClickHouse,error)` is the
source recovery-aware getter. Future real flush must capture that exact instance,
then obtain `TryKeepAwakeBackground` or urgent `WakeBackground`, and retain its
lease until the managed collector is stopped/joined. Public ClickHouse.Exec is
foreground; no background schema executor is available yet. This core performs
no usage-engine query/write/wake and does not work around that missing seam.

Private real HTTP peers cover OTLP acceptance, partial-rejection retries, original
17-pending/8-acknowledged span accounting, opt-out/Close cancellation and point
cleanup. HTTP acceptance never increments `Exported` or sets `CollectorReady`.
Only later real collector drain counters can establish confirmed exports. The
private endpoint accepts literal loopback HTTP only, without proxy or redirects.

## Assertion evidence

`testdata/map_source_assertions.py` retains exact original expressions and maps
13 source cases/60 assertions in `docs/parity/telemetry-source.json`, individually
to current Go predicates/file/line/hash. Flush tuple checks also carry exact
invocation references. The other source rows remain explicit pending obligations;
all ignored original cases are retained. These authored mappings await independent
review and do not modify the immutable global baseline ledger.

Each helper/service/OTLP/schema/transport addition first observed a missing-API
RED. A concrete shutdown regression then observed semantic RED0.444s: pending
point cleanup could repopulate a buffer cleared before worker join. Final clear
now follows the join, matching source shutdown. One earlier private peer fixture
blocked its own httptest.Close because it relied on request cancellation without
reading the body; its owned test was stopped with stack evidence and corrected
with an explicit peer release, retaining all result assertions.

Remaining full integration obligations include managed executable identity,
verified installer/recovery/log rotation, actual collector delivery and background
schema execution, independent sampling/native/profile adapters, stable persisted
analysis schedule/dismissal, root HTTP/daemon binding, and every ignored source
gate. No real collector, native ClickHouse, cloud, user profile, commercial agent,
download or daemon execution occurred for this core checkpoint. Source
`server.blocking` remains unbound while the leaf's independent P2 recheck is pending.

Final scoped command `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/telemetrycollector ./internal/telemetry -timeout 40s` passed collector
3.854s and leaf cached PASS. Production is stable for independent review; no
full-feature, native delivery or daemon readiness claim follows from this gate.

## Independent P3: source floating resource semantics

Independent review identified that Go math.Max propagates NaN while source Rust
f64::max retains the finite sample. New tests observed RED0.439s for both NaN/
finite orders and for OTLP encoding failing on a present NaN metric. The maximum
helper now retains the finite operand; both-NaN remains a present NaN. Metric and
spike OTLP values follow serde_json::json!: present NaN/+Inf/-Inf fields encode as
JSON null, finite values remain numbers, and absent optional metrics stay absent.
No resource value is rejected by an invented finite-only gate.

Full collector scoped race command after this correction:
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/telemetrycollector -timeout 40s` passed3.891s. Original source assertion
rows and tests were retained. Production is frozen for independent replay; no
Phase3 or host binding was added.

## Approved Phase3 authored code checkpoint

Coordinator approved the native identity leaf, fractional birth matching, staged
regular-member archive installation, log inode safeguards and exact recovery of
known versions0.162.0 and0.163.2. The selected release is now0.163.2 from the
coordinator's official metadata verification; source0.162.0 remains preserved in
`testdata/collector-release-provenance.json` with all original archive hashes.
Metadata verification is not selected-binary configuration/delivery verification.

Physical APIs: `NewManagedRuntime(*processidentity.Inspector)`, its
`RecoverOwned`, `StartManaged`, `Close`, `Registration`; collector `Stop`,
`Alive`, `Identity`, `Endpoints`, `ExporterStats`. Usage owner confirmed the
captured engine+background lease must outlive confirmed Stop/startup/recovery
joins. Lease pins idle parking, not Engine.Reinit/Close; future host must detect
engine replacement and close collectors before engine teardown. No foreground
schema call or usage write/wake was introduced.

The runtime fences accepted work and cancels startup/HTTP on Close; recovery
once begun retains ownership lock through identity checks/signals despite a
cancelled observer. Child cleanup has a sole nonreaping observation/Wait owner,
TERM→five-second grace→KILL, joined rotation and exact identity registration.
Timed Stop/Close reports an error and retains cleanup ownership for retry.
Installer streams a maximum400MiB pinned archive into unique owned staging,
rejects escaping/duplicate/nonregular target members and preserves prior
binary/stamp through failed publication. Existing local stamp/cache trust is
source behavior, not a new upstream authenticity claim. Logs use private append
files, source startup rotation and600s copy-truncate of the same live inode.

Every pure/injected/owned-file slice first observed missing-API RED. Latest
combined scoped race passed collector3.923s plus processidentity cached PASS.
Four additional nonignored source cases/sixteen assertions now have exact authored
Go condition/file/line/hash references (total collector author mapping17/76).
All independent review and global ledger certification remain separate.

Coordinator-only `managed_native_test.go` contains four private C lifecycle
fixture groups, exercising exact predecessor/current executable paths, stale
birth refusal, live-owner/config preservation and relative startup cancellation.
Both exact version directories are fixture-owned/pre-stamped, preventing fallback
to a download even on an ownership regression. Tagged compile-only command
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,otto_telemetry_native
./internal/telemetrycollector -run '^$' -timeout 20s` passed1.438s after the final
cleanup-only fixture change. **No fixture case, cc invocation, actual process
inspection/signal, downloaded executable or OTEL/ClickHouse process ran here.**

All five original ignored cases/42 assertions plus the three shared recovery
helper assertions stay pending. The disabled fixture explicitly exercises the
recovery component; full telemetry service startup/status/persistence binding is
not certified by constructing a disabled config. Real collector compatibility,
all-signal delivery, sampling/profile values, background schema execution,
analysis persistence and daemon integration remain required later gates.


## Phase 4 source classification correction

The reviewed [Phase 4 proposal](../../docs/plans/telemetry-phase4.md) supersedes
earlier no-foreground-schema/ExecBackground assumptions: source schema ensure
uses **captured ch.Exec** inside the actual outer background lease, including its
foreground idle stamp. No ExecBackground seam is required or requested. Scheduled
Analyze also preserves source foreground Engine queries. The background no-wake
rule describes nonurgent flush acquisition, not all telemetry operations. Never
use Engine.Exec for flush schema or switch captured generations mid-batch.

Coordinator separately approved a narrow opt-out privacy/correctness adaptation:
fence pending-point cleanup by consent epoch so canceled old work cannot refill
cleared buffers, including after reenable; cancellation while enabled still
requeues unsent data. This needs a delayed-cleanup RED before its implementation
and must remain labeled a source ordering delta. Phase 4 is plan-only here.

## Phase 4 first core/service slices (author checkpoint)

Coordinator approved consent/persistence/start/worker/captured-lease/managed-flush
slices, without native sampling/profile, HTTP or app wiring. Consent cleanup first
failed with two actual delayed-cleanup failures (disabled and disable→reenable)
at0.447s; a separate consent epoch now discards revoked pending points while
enabled config cancellation requeues the unsent tail. Focused race then passed
1.477s. This is an approved privacy/correctness adaptation, not source-equivalent
ordering; all original source expressions remain retained.

Missing-API REDs preceded bounded persisted-state/private atomic save, Start,
captured schema/flush/worker and Overview APIs. Start owns genuine ManagedRuntime
recovery even disabled; invalid config falls back to source defaults. Optional
recovery/save errors become safe source status errors. Cancellation returns a
reachable nonnil Service+error while accepted startup/recovery cleanup remains
owned; private blocked-reader regression proves timed Close refuses to claim a
join/release the lock, then succeeds after release. Caller must Close a nonnil
owner on either return path before tearing down borrowed usage.

Start now launches the real export worker; no fake second sampling worker is
installed. Exact scheduled foreground Analyze/dismissal and bounded historical
Overview queries are physical, with source save/schedule/dismissal predicates.
Worker source constants remain1s/60s/15min, drain min11s/max25s/poll500ms. Captured
schema executes actual c.Exec inside its background lease, including the source
idle stamp; replacement refuses cache publication/schema rerouting. A private
usage HTTP fixture verifies the actual concrete lease and query calls; it only
preseeds the source compaction marker to isolate separately tested maintenance.
Nonurgent parked flush preserves the request and does not wake/start anything.
No new usage accessor or Engine.Exec schema substitution exists.

Managed flush code retains the lease until confirmed child Stop; failed cleanup
returns/retains reachable child+lease and Close surfaces error rather than freeing
usage. StartManaged's nonnil child+error cleanup shape is documented for that
case. Full real-child flush/drain/error-path integration remains coordinator
verification pending; private HTTP acceptance does not certify delivery.

Final author command (after new lifecycle/overview tests):
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/telemetrycollector ./internal/telemetry -count=1 -timeout45s`
passed collector3.964s, leaf1.153s. Earlier missing-API/semantic REDs and focused
GREENs are separate from this full scoped outcome. Two more original cases/six
assertions now have exact Go condition/file/line/hash mappings: collector authored
mapping total19cases/82assertions, awaiting independent review/certification.

Coordinator independently reported actual private C process gates GREEN2.799s in
`reports/local/telemetry-native-process-gates.log`: both allowlisted versions,
recovery/decoy/live owner, changed birth refusal and relative canceled startup.
These are **component ownership evidence**, not real OTEL, the complete Start
recovery scenario or all five original ignored gates. Author executed no native
process, inspection/signals, download, collector, ClickHouse engine or profile.
Actual selected0.163.2 delivery/compatibility, independent Phase4 review, full
ignored gates, native adapters and root/HTTP/server.blocking composition remain
explicitly pending.

## Independent Phase 4 retained-cleanup and persisted decoding fixes

Reviewer-owned `review_regression_test.go` was retained unchanged (SHA256
9f7b8c971880ec0e1586392ca2eaa575c9ae9a14f63a1af53fe466ca015fdc86).
Author independently replayed the original failures: RED0.353s, all three
source-accepted persisted forms lost last_analysis_at17, and a historical
canceled Stop wait kept a real usage lease pinned after actual joined cleanup.

Close now rechecks retained Collector.Stop after ManagedRuntime.Close confirms
cleanup, then closes/removes that exact lease when both succeed. Historical
context-canceled/deadline waits do not become permanent cleanup failures. A new
owned-peer regression also verifies a timed Close retains lease+owner lock while
the join is blocked, then a later Close succeeds and allows real usage parking.
Genuine terminal cleanup errors continue to surface and retain ownership.

Persisted decoding now reuses shared serdejson.Schema/Parse rather than a Value
preparse or local scanner. Ordered derived-struct sequences, unknown IgnoredAny
number overflow/lone surrogate values, and known strict field/nested DTO checks
follow their source distinction. Known invalid numbers/DTOs still cause whole
state fallback. No parser or shared serde implementation was added/changed.

Original review + focused regressions passed race1.512s. Final scoped command
`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5
./internal/telemetrycollector ./internal/telemetry -count=1 -timeout45s`
passed collector4.012s/leaf1.239s. Independent replay remains separate. No native
process, collector, download, real engine or profile ran. Any additional
reviewer-staged span/log requeue consent race is a separate source-shared privacy
adaptation under coordinator review, not certified by this fix.


## Final independent review closure and ownership refinement

The coordinator approved extending consent fencing to the source-shared span
requeue race. Author replay first observed RED0.341s: enabled-only config control
passed, disable→reenable resurrected one revoked span. Each drained batch now
captures a mandatory consent origin; requeue checks it atomically with Enabled
under the queue lock. The review helper changed only to capture/pass that token;
both original assertions remain. Focused race passed2.747s.

The genuine I/O-error follow-up independently failed0.345s: the actual preclosed
private log yielded os.ErrClosed after real Stop/rotation/registration/owner-lock
cleanup joined, but the usage lease still prevented parking. Root explicitly
refined the earlier conservative policy: confirmed join and historical diagnostic
are distinct. First Service.Close now surfaces the I/O error and releases the
joined lease; subsequent Close returns nil once no unresolved owner remains.
Safe Status preserves the generic diagnostic. ShutdownComplete() is the readonly
actual ownership receipt the host must check before freeing borrowed usage. A
blocked child/recovery/rotation join still pins its lease/lock and returns timeout;
no unconditional release or fake joined state was added. Stop/Runtime historical
diagnostics remain separate from their actual completion channels.

Final focused review plus owned regressions race passed1.530s. Independent
reviewer replay of all frozen TestReview cases passed1.385s, log
/tmp/otto-telemetry-phase4-independent-review-final.log. Final full scoped race
passed collector4.072s/leaf1.154s with the same bounded command above. No native
process, OTEL, download, real engine or profile ran. Three review file hashes:

- review_regression_test.go:9f7b8c971880ec0e1586392ca2eaa575c9ae9a14f63a1af53fe466ca015fdc86
- review_joined_error_test.go:7fa14948e64468081632b972698ca8a797f2d7ec7547af5a42870b7d3a0d5ee3
- review_consent_race_test.go:53bca21427d7a7b52a4f42fc46dae4fc4561d2135e66709438c2cd3d513bc563

This closes the concrete review findings and controls; it does not certify real
collector compatibility/delivery, complete source assertion parity, native
sampling/profile or root HTTP/daemon composition.

## Actual Lane A attempt 1 and watchdog correction

Coordinator executed official OTEL0.163.2 with actual Usage ClickHouse26.7.
Inner tagged Go Lane A passed29.88s, verifying real traces/logs/gauges, raw/minute
rollups, schema, actual worker status and managed/service cleanup receipts in
reports/local/telemetry-real-lane-a-attempt-1. Outer watchdog FAILED: its
unconditional SIGKILL received EPERM for a group containing only the exited,
unreaped zombie leader. All managed cleanup receipts were true and coordinator
independently checked the three recorded PIDs absent. The failed attempt report
is preserved and is not relabeled an overall successful gate.

Pure Python tests first reproduced zombie-only EPERM with the extracted old
unconditional behavior (semantic RED0.055s). The watchdog now inspects actual
membership after confirming wait ownership: exited leader+no live followers
means no dead-group signal, reap only the owned leader, join log reader and
recheck followers read-only. Live followers still require strict owned-group
kill; unknown inspection and lost ownership fail closed. No signals are made
after reaping. Five pure injected tests passed0.001s, covering zombie-only,
live follower, ownership loss, unknown inspection and post-reap unexpected live
follower. No subprocess, native binary or actual integration retry ran by author.

Root separately reported raw ProcessResources injected gate PASS1.229s and tagged
fixture compilation PASS. These are not a native resource-measurement result.
Trace/Profile/genuine sampling prerequisite staging is approved next; source25
and remaining native/full-feature gates remain pending.

Coordinator actual Lane A attempt 2 is overall PASS27.983s (inner Go27.86s),
official OTEL0.163.2 plus Usage ClickHouse26.7. Evidence is retained under
reports/local/telemetry-real-lane-a-attempt-2 and telemetry-real-lane-a-launch-2.log:
watchdog cleanup joined true with no owned children. Attempt 1 remains overall
failed, unchanged. Neither lane supplies the absent native resource/Profile/UI
cohort prerequisites or certifies the original 25-assertion all-signal case.

## Native prerequisites, authored checkpoint (not an execution result)

Root captured missing-API REDs in telemetry-native-prerequisites-red.log and
telemetry-sampling-lifecycle-red.log. The authored source now includes exact
weighted-frame sanitization and spike rules, Trace historical integer decoding,
Profile own-PID `/usr/bin/sample` ownership/temporary-file/consent fences, and a
separate managed sampling worker. Public Start composes the genuine readonly
ProcessResources adapter; private injected-runtime fixtures have no automatic
native adapter. Raw observations select verified daemon/current Usage child/
registered collector incarnations only and recheck registration on publication.
The first process CPU is absent; subsequent values use pinned sysinfo0.39.6 Apple
counter/timebase arithmetic. Reset and revision fences reject an already-running
sample after opt-out, including disable then re-enable.

No Wails bundle/cohort receipt exists here: UI remains absent, and the hosting Go
process is measured once as daemon. No source old-Tauri suffix is accepted as
proof of Wails identity. Source all25 and the other ignored requirements remain
pending. Author performed formatting/source inspection only for these Go files;
coordinator owns bounded injected/native verification and any actual Profile.

## Dedicated original25 fixture staged (code only)

After coordinator private collector/sampler race PASS10.794s/1.234s, the separate
Darwin/cgo opt-in TestCoordinatorRealTelemetrySource25 is authored. Public Start
must obtain initial readiness from genuine native sampler -> managed OTEL/schema/
drain, without injected gauges, direct producer/schema setup or ready flags.
Original25 expression hashes and exact Go predicate refs are retained; runtime
receipt tracks all25, four span admissions, four signal tables, five TTL tables
and actual poll-bound invocations (zero is allowed when source's while body is
never entered). All source360/30/40/60/120/30s bounds and sleeps remain unchanged.
The final MaybePark is immediate before Close, with no extra polling to mask an
ownership failure. Actual native Profile uses own PID. UI remains absent in this
isolated source fixture; no Wails cohort measurement is claimed.

Watchdog --lane source25 selects only that fixed test, source25.json receipt,
14m Go test ceiling and900s independent wall. Lane A remains its existing8m/600s
mode and separate lane-a.json evidence. The outer runner requires original25 row
provenance/completion and exact nonpoll invocation counts in addition to real
PASS and joined cleanup; an OTLP ack or incomplete receipt cannot certify it.
Eight pure injected Python watchdog tests pass0.003s, including the original5
ownership tests and new missing/duplicate/forged/incomplete provenance checks.
Author performed no Go compiler, process/native or actual integration execution.
Coordinator tagged compilation and native execution remain pending; original25
is authored, not certified.

### Actual source25 attempt1: recovery RED retained

Coordinator ran the finished source25 binary SHA256
1a874ac39443c12c5434c42d4ccb24b2ca5d9edd8b7764608aae7d371d6aaf15.
Attempt1 failed row18 after168.478s with all original source rows1..17 complete,
including genuine sampler-driven initial readiness and park/wake. Rows19..25
were not reached. Cleanup joined with no owned survivors; watchdog removed only
its owned private root. Evidence remains reports/local/telemetry-real-source25-attempt-1.
The captured collector log was empty; no speculative exporter error is invented.

Code tracing found Go's early captured-retirement rejection before its normal
source getter can request Engine healing. That rejection adds60s backoff; the
next getter then discovers the dead object and requests heal but adds a second60s
backoff before a real flush can use the replacement, exhausting the original120s
recovery bound. Coordinator's focused private regression independently failed:
retirement detected but only the original actual private Engine start observed
within1s. Healthy-replacement negative control passed. Retained RED is
reports/local/telemetry-retired-capture-recovery-red.log (package1.476s).

Root approved the minimal immediate-heal request at this rejection boundary.
Only a current config and SAME currently captured dead object invokes existing
Engine.TelemetryClickHouse; returned object is ignored. Per-capture dedup avoids
issuing repeated heals from drain and post-drain checks. Healthy newer objects
are not restarted. Stale settlement publication remains refused; captured leases,
60s retry backoff and original120s source bound are unchanged. Fix is authored;
private GREEN, independent review and actual source25 rerun remain pending.

Coordinator subsequently verified the immediate-heal fix with full private
telemetrycollector race PASS10.893s, including the original failing retirement
regression and healthy-replacement negative control. Evidence:
reports/local/telemetry-retired-capture-full-private-race.log. Production is frozen
for the exact actual source25 rerun. This private GREEN does not relabel failed
attempt1 or certify unreached source rows19..25; all original deadlines remain.

### Exact actual original25 attempt2 PASS

Coordinator's exact rerun passed151.840857666s overall, exit0, all25 source rows
complete and original predicate/loop/deadline behavior unchanged. Actual source18
replacement recovery now succeeds after the minimal immediate-heal correction;
actual native own-PID Profile, sanitized frames/cooldown, TTL changes and immediate
final MaybePark also pass. Source rows3/5/23 retain4/4/5 loop invocations; poll
bounds retain actual invocation counts, including zero when a source loop body is
not entered. Evidence: reports/local/telemetry-real-source25-attempt-2/source25.json
and watchdog.json. Finished binary SHA256:
0061a718129fe5aa746a7cba894bebf974a5434da13a6aff6d9b8dcbb588f0d6.
Cleanup joined true, remaining_owned_pids empty. Root retained its newly owned
private data for inspection/cleanup; author performed no profile/process actions.
Attempt1 row18 failure and Lane A attempt1 watchdog failure remain unchanged.

This certifies this original25 isolated Darwin case only. Other ignored groups,
independent expression review, telemetry daemon HTTP/settings/instrumentation and
actual Wails-owned UI cohort attribution remain separate. No idle500MB, whole
build/E2E timing, full telemetry feature or whole-product certificate is inferred.

## Shared actual Inspector and headless host entry

StartWithHost(ctx,engine,dataDir,config,HostResources{Inspector,Headless}) now
requires one actual Inspector and explicit development/headless UI absence. That
same pointer is used by ManagedRuntime and real ProcessResources/sampler identity
checks. Public Start is a genuine wrapper constructing its Inspector. Missing
Inspector or nonheadless receipt-free host refuses before startup; no fake UI
process/counters are accepted. The new daemon helper borrows its actual Usage,
Manager,bus,Store and Inspector and returns any accepted partial owner for Close.
Application wiring and Wails cohort identity remain root-owned/pending.

The new host tests first failed missing API compilation using an off-graph overlay,
then passed privately. Full scoped race leaf1.148s/collector10.769s/http2.557s is in
/tmp/otto-telemetry-host-http-full-race.log. No author native collector/Profile or
engine process was executed. Existing exact source25 evidence remains separate;
this constructor composition is not silently added to that older binary proof.


## Neutral desktop receipt, private ownership checkpoint

RegisterDesktopHost now accepts only the neutral opaque hostreceipt.Receipt;
collector has zero desktop package dependencies in the actual dependency listing.
Nativebridge owns real native capture and a trusted internal Go issuer; no request
PID/JSON metadata can create authority. Explicit NativePending host mode awaits
that receipt without claiming headless or measured UI state. Public headless Start
still selects genuine development absence.

Selection retains source UID/framework/4basenames/resource-coalition rules,30s
cache and16 desktop-related slots (shared daemon/host once plus15 children).
PID+birth dedup prevents double-counting the Wails/daemon process. Cached children
are revalidated by exact identity/cohort; raw reads already check pre/post identity.
Registration revocation fences UI publication and joins admitted samples; a timed
Close retains the join, and Service.Close also waits it before shutdown-complete.
Pure/private injected tests verify reused PID, changed cohort, enhanced-security
WebContent, source cap, cache and blocked-publication/Close barriers. They cannot
certify actual AppKit capture or true WebKit ownership.

Meaningful missing API REDs preceded both packages. Final full private race
passed collector10.934s, leaf1.259s, nativebridge1.246s and HTTP3.222s, log
/tmp/otto-telemetry-neutral-receipt-full-private-race.log; daemon seven helper
cases passed2.436s separately. No actual native process/app/profile ran by author.
Root's future OnDomReady actual-bootstrap receipt hook/probe remains unimplemented
here; source25's older actual binary is separate evidence and is not extended by
these private results.
