# Script child candidate: review gate, not runtime implementation

The Go supervisor is a leaf. It runs no JavaScript and is not mounted into the
API engine. Private executable peers certify process/protocol behavior only.
The approved Rust module now exists as code only; this agent has not edited
any Rust manifest/shared main, built a candidate, or executed a VM. Its byte-exact
source-region/whole-function proof is candidate-source-provenance.json. The
concrete Darwin host-launch design is CONFINEMENT.md; root approved code-only
NewConfined implementation. Actual VM/capability gates remain unexecuted here.

## Frozen source authority

The coordinator captured all 53 current-source cases (48 pre/five post), with
no harness failure, using the exact scripts.rs module and source-locked feature
closure. Report script-source-oracle-full.json SHA-256:
`e7274e3eb56a4964cc4b6e5d3a5d65b4a798170eaf4c22ea7d65ce6dfb8e285f`.
Build provenance SHA-256:
`e337d4efdbab3a3a113bbf145ac714232aaae58533218a9bf36e8458b08532ec`.
It checks 160 source-locked package versions/checksums and reports no common
source-package feature differences. Source binary 28,670,176 bytes, SHA-256
`517ddc4a15330c712e41b2a317fd26c6cb7bd7d62ff6f08a442cc90b6002941c`.
Capture 1.970 seconds and max child RSS 14,008,320 bytes are source-oracle
observations, not production candidate or whole-app acceptance. Staged source
builds 32.26/16.58/10.38 seconds are not comparable cold/warm app benchmarks.

`testdata/source-outcomes.json` freezes all observed source outcomes with their
report/build hashes. The 53 decoder subcases preserve every field/type/default;
they do not execute or certify a candidate VM. Original corpus manual expected
subsets remain unchanged. In particular source JSON.parse on the lone-surrogate
input produces the captured SyntaxError and empty logs; that source observation
is authoritative and the earlier manual subset contradiction remains visible.

## Proposed runtime module and ownership

After root review, the runtime owner adds a standalone module such as
support/sql-ast/src/apiclient_script.rs and an early apiclient-script dispatch in
the existing distributed executable. Dispatch precedes SQL protocol parsing and
never initializes a JS Context in the persistent SQL/regex PID. One fresh child
accepts exactly one source ChildJob through stdin EOF and emits one source
ScriptOutcome then exits. Do not add another persistent worker/process or a
Rust daemon proxy. The Go composition injects the absolute owned executable.

Pin latest stable Boa =0.22.0 (same source engine) with source defaults float16,
xsum, temporal. No Intl, system-time-zone, Annex B, Boa runtime/web/host APIs,
module helpers, JS scheduling loop, Node process/require or fetch callbacks.
The VM-specific extraction must preserve exact PRELUDE/PRE_PM/POST_PM, source
string construction/epilogue, Context defaults, million-iterations PER LOOP,
recursion512, escaped-string conversion and typed inner RawOutcome decoding.
Record source/function/wrapper hashes; compare source/candidate whole functions
and the actual 53 outcomes. Keep all user code as real ECMAScript, never pm regex
substitution, transpilation, patched diagnostics or manually emulated coercion.

Extract only the engine/one-child pieces. Go already owns child spawning,
semaphore, deadlines and cleanup, so candidate need not link source Tokio
parent-supervision code or any source daemon crate. Root owns dependency pins,
latest-stable resolution, features/lockfiles, absolute packaging/signing and
measured build/distribution cost. Current leaf serde_json differs from source
1.0.151; current stable production dependencies must pass exact differential
error/number/order tests rather than silently downgrading or normalizing them.

## Process boundary and limits

The proposed Rust early child branch applies best-effort RLIMIT_CPU15 seconds
and RLIMIT_DATA512MiB before reading user input or creating a VM. Use direct
child initialization, not an unsafe Go post-fork hook. The source 20ms peak-RSS
watchdog starts before stdin reading, uses macOS byte/Linux KiB accounting and
exits86 over512MiB. Refused limits must be observed honestly; macOS data limits
alone are not enforcement. The watchdog plus parent ten-second wall deadline
and kill/reap are required. Engine heap or instruction limits are supplementary.
Source input has no guessed new2MiB cap. Output cap is32MiB in the parent; valid
JSON+whitespace at the capped prefix can succeed if the child exits successfully.
A capped producer that remains alive must time out and be killed/reaped.

The Go runner has four daemon-wide slots, including separate Runner objects;
queued cancellation starts no child. It copies trusted executable arguments,
uses empty environment and a fresh private CWD per job, inherits no ExtraFiles,
and owns the process group/stdio. Caller cancellation and Close are host errors;
source spawn/exit/OOM/parse/timeout failures retain source outcome defaults.
RunPre/RunPost blank scripts bypass the process and clone snapshots. Context
struct/map/header order is tested, avoiding Go-map conversion of ordered header
Value objects. Parent auth/environment/secret-host binding/redaction and durable
runner integration are later feature work.

Cleanup is single-owner: I/O goroutine never Waits. Darwin kqueue NOTE_EXIT and
Linux Waitid WNOWAIT observe exit without reaping. Only Run calls Wait after
exit+I/O, or signals the still-unreaped owned process group first on timeout,
cancel/Close/error then joins I/O/observer and Wait. Thus cleanup never signals
a recycled PID/group. Darwin behavior is actually tested including late observer
registration; Linux source exists but no Linux execution claim is made here.

## Capability review before actual candidate VM execution

Source Context::default may install SimpleModuleLoader rooted at CWD, although
source eval does not drain promise jobs. Absence of explicit host functions is
not proof of absent filesystem capability. Review OS confinement independently:
only owned helper/libraries and fresh scratch, no profiles/Keychain/state,
network, process creation, shared worker descriptors or executable scratch.
No sandbox flag or VM context is accepted as fake proof. Supervisor verification currently
runs trusted private Go peers only. NewConfined builds the reviewed Darwin
launcher but has not executed it here; actual sandbox/RLIMIT/watchdog gates
remain required before live untrusted JS integration.

Use separate synthetic capability probes beside the frozen53: dynamic import
from an owned outside-CWD module, constructor/Function escape attempts, deferred
promise/async behavior, host API presence, and guarded attempts to read an owned
sentinel outside permitted scratch, connect to an allocated private peer and
spawn a harmless owned probe. Use no real provider/profile paths or remote
requests. Kernel denial probes must prove actual confinement, not merely see
undefined JS globals. Preserve source Context in the source oracle; any
production loader/security deviation requires explicit root review and source
comparison. Root decides and owns the confined launch/child mechanism.

## Nine gate status and next execution sequence

| Obligation | Current evidence | Remaining actual candidate gate |
|---|---|---|
| Wall timeout | Private sleeping/blocked-input/capped peers, shortened fixture deadlines, kill+Wait before return | Actual hostile JS ten-second deadline, following source loop behavior |
| Crash | Real exit23 and SIGKILL status, defaults and next job | Actual candidate abort without host/syntax-worker loss |
| Env/limits | Real empty child environment and no inherited private parent file | Real early CPU/data application/refusals and descriptors including live syntax pipes/sockets |
| OOM exit | Real exit86 gives exact source memory error | Actual memory growth/watchdog86/20ms units+overshoot, one bounded allocating child |
| Four slots | Four real blocked children across two Runners, canceled fifth never spawns | Four lightweight VM children plus queued fifth; do not allocate4x512MiB merely to test admission |
| Output cap | Real32MiB valid/overcap prefix and stalled producer with deadline/reap | Candidate large output within source limits and allocation accounting |
| Bad protocol | Real malformed/wrong-type/default child output and source serde diagnostics;53observed-outcome decoding | Actual candidate serialized outcomes/errors match full source rows |
| RSS watchdog | NOT implemented/certified by Go runner; declaration is not enforcement | Actual Rust watchdog/limits, parent sampling/hard abort guard and retained RSS after reap |
| Disjoint runtime | Fresh distinct child PIDs and parent descriptor isolation | Kill/cancel/crash/OOM candidate while real persistent SQL+regex replies/PID survive |

Root review first. Then root/runtime owner writes the Rust module and reviewed
dispatch/manifests, builds one pinned candidate in the existing shared target,
and captures the exact53 full outcomes under confinement, with all mismatches
retained. Run the nine process/capability obligations and one/four-job mixed
workloads before parent integration. Measure dependency setup vs cold/unchanged/
single-edit build+gate, peak/retained build bytes, compressed/unpacked two-arch
release delta, spawn-to-outcome p50/p95, idle syntax-process/daemon RSS before and
after linking Boa, active one/four-child RSS/CPU, watchdog overshoot and memory
after all children reaped. Do not claim whole-build<60s or app-idle<500MB from
this source helper or private-peer test time. No reduction of source concurrency,
silent feature disabling, persistent VM reuse or partial script interpreter is
approved to meet a resource number.
