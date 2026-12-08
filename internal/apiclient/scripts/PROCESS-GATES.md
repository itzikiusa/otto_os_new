# Proposed actual-candidate process/resource gates

Plan only. Root must review instrumentation, allocation bounds and native helper
changes before implementation/execution. Worker will not execute VM/native gates.
No production wire field, JS global, loader change or fake Tauri/runtime surface
is proposed. All actual script jobs must use existing NewConfined and its single
Start/process-group/nonreaping-observer/Wait owner. Root alone compiles, signs,
verifies, records mandatory SHA and executes explicit opt-in tags serially.

## Established evidence and limits

Root's final source+kernel run has61 passing test events:53 complete source
outcomes,six native cases,two enclosing tests. The unchanged C25 mutation selftest
and identical registered-image positive mmap pass; confined scratch mmap now
fails as required under explicit JOB deny. This proves those six cases on that
OS/artifact, not Mach lookup, all nine process obligations or resource budgets.
107 default supervisor/policy fixtures are separate synthetic/structural proof.

## Phase A: owned-process observation and low-memory safety preflight

Propose two private, nil-by-default readonly observers on Runner: after Start
and nonreaping observer registration, report the owned PID/start time; after the
sole Wait, report PID/ProcessState/elapsed. No public Options/Job additions,
stdout/stderr or user callbacks. Tests set them through the private underlying
ConfinedRunner.runner. Callbacks must not block normal lifecycle; production nil
means no behavior/output change. Every Wait path is observed once. Parent tests
never signal an arbitrary saved PID: injected crash signals run synchronously
while the owner's child is still unreaped, or use original context cancellation.
No observer callback may Wait/reap independently. Tests first must prove callback
ordering, one completed event, no slot release before Wait and untouched107cases.
Root may prefer an equivalent private observation seam; none exists yet.

For initial resource safety use targeted `/bin/ps -o rss= -p <ownedPID>` only,
never a full process/command/env listing. Its KiB output is converted explicitly;
sampling commands have100ms bounds and a20ms target interval. Sampler errors
cancel the original script context and fail the gate. It never kills by PID:
only the actual Runner owner signals/reaps its group. Capture actual sampling
intervals/latency, peak and post-Wait ProcessState rusage (macOS byte units),
not merely intended frequency. Sampling overhead is test instrumentation, not
product CPU. Root can instead approve a fixed native proc_pid_rusage sampler
against the same observed PID; do not add an unreviewed runtime dependency.

Before any512MiB attempt, run a finite <=64MiB Uint8Array allocation preflight,
with an intentionally low independent threshold. Assert the sampler reaches
that threshold, original-context cancellation kills/reaps, slot becomes reusable
and the same live SQL/regex worker remains intact. This validates safety path and
units at low memory. If observation/sampling/cancel/reap fails, do not run OOM.
Record the actual Rust baseline and allocator overhead before selecting final
thresholds. No source watchdog success is claimed from this safety-abort case.

## Phase B: one actual watchdog case, never four OOM children

Proposed review bounds: one actual JS child,1MiB Uint8Array chunks held in an
array; touch pages; pace each allocation with fixed finite2ms work; at most540
chunks. No exponential string doubling, unconstrained loops, arrays of millions
of boxed numbers or4x512MiB pressure. Source child512MiB20ms peak-RSS watchdog
must exit86 and parent retain exact source memory error/defaults. Proposed
independent sampler cutoff544MiB, review ceiling576MiB observed peak (512+64MiB
overshoot). Root approved staging these numbers after the passing low-memory preflight;
intended pacing is not a hard real-time guarantee.

A safety cancellation, sampling failure, normal completion of the finite540chunk
program, wrong exit, exceeded review ceiling or source10s timeout is FAILED OOM
certification. Report it faithfully; do not label independent abort as watchdog86.
Keep source10s parent deadline unchanged and overall test bound15s. Context kill
and Wait must finish before another allocation case. Record RSS samples, returned
rusage peak, wall/CPU, reason, source error, source512 limit and observed overshoot;
verify memory returns after child reap. Root must approve the exact allocation
program/total finite bound before executing it. Only one near-limit attempt per
run is proposed; do not tune repeated live OOM experiments automatically.

## Remaining actual-candidate obligations

| Gate | Actual job/operation | Required assertions and honest limits |
|---|---|---|
| Wall timeout | Finite bounded work in fresh function frames, each frame <1M accumulated iterations, total work far above10s, negligible allocation | Unmodified10s deadline, exact source timeout/defaults, owned child reaped and slot reusable; do not confuse frame-iteration/recursion errors with wall timeout |
| Crash | Owner-held SIGKILL of a busy actual candidate child before any Wait | Exact source signal failure/defaults, no parent/syntax loss, next fresh job works; controlled signal injection is not a naturally occurring VM crash |
| Caller cancel/Close | Busy low-memory nested-loop jobs, cancel and Close separately | ctx/ErrClosed, kill+Wait and observer completion before return, new Runner works; no surviving process group |
| Four slots | Four lightweight busy VM jobs, fifth queued, then cancel fifth and active jobs | Exactlyfour actual started events, fifth never starts, active children distinct from syntax PID, slots released only after Wait; no OOM workload here |
| CPU backstop | Optional separate test with ONLY private fixture wall timer extended beyond15s | Actual child CPU limit should terminate near15CPU seconds; production10s stays unchanged. Requires root approval of extra bounded test time; measure actual CPU not wall. DATA/RLIMIT refusals remain separate below |
| Output cap | Real VM outcomes sized below/exactly/over32MiB using fixed ASCII logs and source envelope overhead | Full below/at outcomes succeed; oversized cannot return successful truncated outcome; report actual exit/parse precedence. Hash/length output only, no32MiB log dumps. Memory sampled; no four large-output jobs |
| Bad protocol | Real request/vars type corruption plus JSON.stringify tampering inside actual VM | Exact source inner RawOutcome error/defaults; outer trusted serde serializer remains valid. Existing peer fixtures prove malformed outer output. Actual malformed stdin needs separately reviewed private raw-payload fault injection, not a fake VM |
| Disjoint runtime | Same real sqlast.Client before/during/after timeout/cancel/crash/OOM, real mixed Parse/IsMatch calls | Capture syntax PID with its existing WorkerStarter seam, same PID/no restart; replies intact, no shared script PID/pipes, no unavailable-worker fallback. Root config explicitly pins owned same leaf+SHA |

Output caveat: source child serializes one structured outcome after evaluation;
script code cannot naturally emit arbitrary outer JSON+whitespace then stall.
The existing synthetic cap-prefix/stalled-writer cases must remain as transport
proof, not be relabeled actual VM behavior. Overcap real writes may fail in child
or truncate at the parent depending on pipe timing; exact precedence requires
matching source-parent evidence, never an invented deterministic expectation.

## Actual environment/descriptor/limit evidence

Production Env=[]/ExtraFiles=nil is structurally verified and peers observed it.
For actual VM, propose root-reviewed native observer of the owned child through
KERN_PROCARGS2 and PROC_PIDLISTFDS: only counts/boolean presence of a synthetic
parent marker, and metadata comparison with a parent-created private FD/socket.
Never log raw environment, command buffers, paths or credential-like values.
Denied observer permission/unsupported API is setup failure, not empty env/FD
success. Preserve root's actual same-child OS observation when possible.

A sibling process cannot portably get another macOS process's soft/hard rlimits.
The copied source resource hook deliberately ignores setrlimit failures, so its
historical return values are not recoverable from source stdout. Do not fake
actual DATA/CPU refusal observations. Alternatives requiring root review are an
isolated diagnostic fixture sharing the exact resource-hook function and getrlimit
(no production JS/wire changes), a narrowly scoped owned-process OS trace, or
retain that sub-obligation unverified while actual CPU termination/OOM prove the
effective backstops. A same-syscall native fixture is not mislabeled direct VM
introspection. No arbitrary diagnostic source script kind/global is proposed.

## Synthetic Mach gate proposal, before native implementation

Use a random128bit owned service name under otto.rewrite.script-probe.*, never
an existing service. Root-owned C fixture allocates receive/send rights, registers
that name, reports readiness through private owned files and remains alive while
clients run. All bootstrap_register/lookup return codes and setup stages are
retained. Outside positive client must lookup that exact live owned service (and
ideally nonce-ping its receive right) before the confined fixed-action lookup.
A missing name/registration refusal is setup failure, not sandbox denial. Record
kern_return_t and mach_error_string separately from errno; only validated actual
permission-denial code qualifies. UNKNOWN_SERVICE cannot qualify.

Host uses the existing unconfined synthetic Runner for server/client positive
controls and NewConfined for the negative fixed action; this Mach-only test is
serial and never mixed with the four-VM admission test (server consumes one
source slot). Server has a bounded lifetime and private stop signal, unregisters
only its random owned name and deallocates every right before normal return.
Fixture cleanup must prove no stale service; emergency Close/group kill is a
failed cleanup, not Mach certification. Existing SDK bootstrap APIs are marked
deprecated; root must verify current registration permission, namespace visibility,
unregistration/rights behavior and refusal semantics first. If unavailable,
consider an owned private-bootstrap namespace in a separate reviewed fixture;
do not probe/alter production services or broaden policy/entitlements.

## Execution and reports

Root reviews Phase A first, then exact single OOM script/thresholds before any
near-limit run; native env/FD/Mach helpers require their own review. Tags and
mandatory candidate/probe hashes fail closed, never skip or discover installed
profiles. Root serially compiles/signs/selftests, runs each phase and retains
all failed records. Record cold/build vs unchanged and fixture overhead separately;
whole-app60s build/500MBidle acceptance is not implied by these process gates.
No implementation or execution of this plan has occurred yet.

## Phase A approved/staged checkpoint

Root approved Phase A only and captured actual missing observedWait API RED
before implementation. New private Runner.started/reaped callbacks are nil by
default. observeOwnedChild binds PID/time immediately after successful Start;
all three existing Wait paths use its returned operation. The sampler's returned
stop function must cancel/join instrumentation before command.Wait; Reaped then
receives actual post-Wait ProcessState. Nil observers return original direct
command.Wait. No constructor/Job/wire/global controls or second process owner.

The deterministic ordering/error tests use no real process. The actual opt-in
scriptprocess gate remains root-only: TestCandidateLowMemoryIndependentRSSPreflight,
mandatory existing candidate binary/SHA, finite24MiB typed-buffer ceiling,
600ms finite warmup, sampled warmed baseline<=32MiB, baseline+8MiB independent
cancel threshold,64MiB sampled/post-Wait review ceiling. Only targeted PID RSS
is read by fixed /bin/ps with empty env and private CWD; each query is bounded
and joined. Sampler is joined while PID remains unreaped; only then actual Wait
and Darwin rusage are recorded. Next actual VM runs with observation reset to
nil. A completed allocation or source timeout does not count as safety proof.

This is code only, not a passed low-memory/resource gate. Root owns formatting,
compile/order tests and all native/VM/CLI/preflight execution for this phase.
No OOM code or attempt was implemented, and Mach helper remains separate.

### Phase A warmup diagnostic and bounded correction

Preserve both actual RED reports: `reports/local/script-low-memory-preflight.log`
and `reports/local/script-low-memory-preflight-diagnostic.log`. The second
captures full Outcome and confirms source RuntimeLimitError at __user61:38,
not a host failure or independent RSS abort. Stable RSS/noabort is not a passed
resource gate. Boa0.22 accumulates loop counts in each call frame; the old
600ms inline timing loops exhausted that frame before allocating.

The staged finite script uses pollClock frames capped at10000 iterations and
waitFinite frames capped at256 batches, with an explicit clock-budget failure.
It still warms600ms and allocates at most24 one-MiB page-touched buffers with
20ms spacing. The user frame touches6144 pages across24 bounded iterations;
no frame has a million timing-loop iterations. Source10s, recursion512, output
limit,64MiB sampled/post-Wait ceiling and baseline+8MiB independent abort stay
unchanged. Full actual Outcome remains in diagnostics. Root must rerun; no
passing preflight, OOM or resource certification is claimed from this edit.

## Phase A actual GREEN; Phase B staged, not executed

Root reports `reports/local/script-low-memory-preflight-corrected.log` GREEN
2.119s: threshold23740416 bytes, independent abort at24002560 bytes, sampler
joined before sole Wait, actual reap and next fresh VM success. Earlier two
RED reports remain. This admits staging one finite watchdog attempt; it does
not certify source watchdog86, all nine obligations, Mach or total app memory.

Staged root-only `scriptprocess` gates:

- TestCandidateSingleFiniteMemoryWatchdog: one540x1MiB retained/page-touched
  buffer program,600ms baseline,2ms fresh-frame spacing, finite clock budgets;
 20ms sampler100ms fixed-ps bound; independent544MiB abort,576MiB sampled and
  actual Darwin post-Wait ceiling,15s caller bound, unchanged10s source timer.
  Source exact failure/defaults plus actual exit86 and >=512MiB peak required.
  Any independent cancellation, source wall timeout or normal completion fails.
  Sampler joins before sole Wait, no PID-based sampler signal. Same owned leaf
  runs separate SQL/regex before/during/after with exactly one syntax process.
- ActualWallTimeout: finite60s low-memory clock work in bounded fresh frames,
  real10s supervisor and exact failure/defaults; actual lifetime/reap recorded.
- ActualOwnerSignalCrash: owner-bound SIGKILL after100ms, joined before Wait;
  exact source signal/defaults and next fresh VM. This is injected crash proof.
- ActualCancelAndClose: distinct actual jobs, same owner cancellation/join and
  exact context/ErrClosed; healthy new Runner after Close.
- ActualFourLightweightSlotsAndQueuedFifth: four distinct real children, queued
  fifth never starts/cancels, then active cancel/reap and released slots. No OOM.
- ActualOutputEnvelopeCap: exact ASCII serialized envelope32MiB-1/32MiB/+1;
  below/at full outcomes, overcap failure cannot be truncated success. Record
  actual parse-vs-child-exit precedence; these are alternative documented source
  transport outcomes, not an invented fixed error. Only lengths/errors logged.
- ActualInnerProtocolCorruption: two unchanged frozen-source rows whole-outcome
  equality, plus separately labeled inner stringify/schema tamper. Supplemental
  tamper observes structured outer failure/defaults, not malformed trusted stdin.
- ActualMixedSyntaxSurvivesScriptStops: same separately piped explicit-owned
  leaf with empty env/privatecwd; real SQL Parse+Unicode Rust IsMatch before/
  during/after wall/crash/cancel/Close, one PID/start and successful calls.

Source scripts/context/limits/loader and production process owner are unchanged.
No RLIMIT-refusal/env-FD/Mach/CPU15s claim is added. All files are code-only;
coordinator must format/compile/review exact scripts before choosing any actual
execution. Do not run the broad tag accidentally: the single watchdog test
requires separate deliberate selection, never automatic retries/four allocators.

## Actual single watchdog result; remaining serialized proposal

Coordinator executed exactly one finite attempt, no retry:
`reports/local/script-single-finite-memory-watchdog.log` SHA-256
`432731fed90c07cf0c7e0fe74de49ccf61188ea3e0c91ea64ae8161ec570cffb`.
Owned candidate SHA `f9377a09df5f521170f4ca95d73ec0261599466eeb2ade830385b1f1f4fc5397`,
70212080 bytes. Actual Run4316816375ns, enclosing test4.43s/package5.681s.
Exit86, exact source512MiB failure/defaults asserted, independent abort false,
no sampling error, sampler joined before Wait, actual reap, slot release and
next fresh VM success.215 RSS observations; maximum sampled538034176 bytes;
post-Wait Darwin peak540131328 bytes (3260416 above512MiB), below approved576MiB
ceiling. User CPU4203145000ns/system74927000ns. Shared SQL/regex child retained
one PID/start and45 successful combined Parse+IsMatch probes, zero failures.
This is one observed watchdog path, not a worst-case overshoot guarantee, whole
app RAM/build acceptance or complete nine-process/capability certification.

Remaining commands are a PROPOSAL FOR ROOT, serial, stop on failure and retain
logs. Reuse the reviewed candidate absolute path+mandatory SHA environment from
the successful run. None selects the watchdog or low-memory/native gates. Do
not rerun the near-limit allocation to obtain a combined report. Each Go command
runs only package scripts with race detector, bounded package parallelism and
no test parallelism; ordinary untagged tests are excluded by exact selection.

```sh
./dev/go test -race -p 2 -parallel 1 -count=1 -tags=scriptprocess -timeout=35s -run '^TestCandidateActualMixedSyntaxSurvivesScriptStops$' -v ./internal/apiclient/scripts
./dev/go test -race -p 2 -parallel 1 -count=1 -tags=scriptprocess -timeout=15s -run '^TestCandidateActualFourLightweightSlotsAndQueuedFifth$' -v ./internal/apiclient/scripts
./dev/go test -race -p 2 -parallel 1 -count=1 -tags=scriptprocess -timeout=40s -run '^TestCandidateActualOutputEnvelopeCap$' -v ./internal/apiclient/scripts
./dev/go test -race -p 2 -parallel 1 -count=1 -tags=scriptprocess -timeout=15s -run '^TestCandidateActualInnerProtocolCorruption$' -v ./internal/apiclient/scripts
```

First command already contains actual wall/crash/cancel/Close as subtests with
same syntax PID, so standalone duplicate lifecycle tests are unnecessary. Four
commands should declare15 pass events including enclosing/subtests if all pass;
record actual counts/failures, not this prediction. Source wall timer stays10s
in every actual job; Go -timeout bounds are enclosing test safety, not changed
runtime limits. Output command is deliberately separate and sequential. Full
Outcome strings are not dumped for32MiB cases. If actual precedence differs,
retain actual RED and inspect original source before changing any assertion.

Pending even after those commands: actual OS env/descriptor/limit-refusal probes,
synthetic Mach positive+negative fixture and any separately approved15CPU-second
backstop. No worker native/actual helper execution occurred to prepare this plan.

### Output-envelope actual RED and fixture-only correction

Root's actual first output-cap run failed all three subcases before reaching the
cap: source RuntimeLimitError while constructing 'x'.repeat(~33M), package0.310s.
Retain `reports/local/script-real-output-cap.log` SHA-256
`c1f69482db139a17df92b042042732d70562ef08bbc43241dd24cffd3cc3fb9a`.
Physical Boa0.22 `src/builtins/string/mod.rs` repeat explicitly invokes
IncrementLoopIteration once per repetition, charging the current call frame.
This is confirmed source behavior, not a reason to change the runtime limit.

Fixture-only correction creates one65536-byte ASCII chunk in asciiChunk's
fresh frame, repeats that chunk <=512 times in finiteAscii's frame, and builds
a <65536-byte tail in a separate asciiTail frame. Each builtin repeat remains
below1M accumulated frame iterations. Requested ASCII payloads33554300,
33554301,33554302 bytes, original exact envelope32MiB-1/at/+1 and all original
assertions remain unchanged. No source/production/VM limit change or OOM run.
Test-file SHA before coordinator formatting:
`41902c521a70803f8549b6818f132f62e81612f6b90a5939cb4962d5935d6461`.
Root reruns only the exact output-envelope test. This edit is staged, not GREEN.
