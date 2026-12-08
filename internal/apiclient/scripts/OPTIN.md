# Root-only candidate and kernel gates

These are staged code, not execution evidence. The worker compiled only the Go
fixtures and ran the frozen identity test. It did not compile C or execute a VM,
sandbox-exec, native probe, socket/mmap positive control or process probe.

Both actual suites are excluded by build tags, not skipped at runtime. Enabling
a tag without its absolute owned binary and mandatory expected SHA fails before
NewConfined or any child. No PATH/default installed helper/source profile or
unsandboxed fallback is discovered. Root builds/inspects hashes and alone runs:

```
OTTO_SCRIPT_CANDIDATE_BINARY=<canonical-owned-candidate> \
OTTO_SCRIPT_CANDIDATE_SHA256=<independently-verified-build-hash> \
dev/go test -p 2 -race -json -tags scriptcandidate \
  ./internal/apiclient/scripts -run '^TestCandidateConfinedFullSourceCorpus$' \
  -timeout 150s
```

This uses actual NewConfined for every job. Original corpus/outcome files are
hash checked, every53 ID is unique and matched,48 pre/five post are mandatory.
Original code and raw ctx JSON are passed unchanged. The source outcome fixture
contains the actual lone-surrogate SyntaxError rather than the retained incorrect
manual subset. Each case logs complete expected/actual JSON, host error and time;
comparison preserves every field/type/null, array order, numeric token and error
string. JSON object member order is immaterial; order observed by a script in
its strings/logs remains exact. No outcome fields are dropped or error text
normalized. A shared120s context and source per-job10s owner bound the run.
Root can first select `/source-pre-mutation$` as a one-case pilot; that is not a
53-case result. Keep all failed rows and full go-test JSON.

## Native probe build/run, not yet executed

Root compiles `testdata/native_probe.c` into an owned canonical artifact using
its platform C compiler, e.g. `cc -std=c11 -O2 -Wall -Wextra -Werror ... -o ...`.
Do not add this fixture to production Rust/Go manifests. Record actual compiler,
flags, source/binary SHA, command/exit and build cost. Root then ad-hoc signs
and verifies the owned Mach-O with codesign before recording the mandatory
expected SHA; signing changes bytes, so an earlier hash is invalid. The code is a strict small
synthetic ChildJob protocol, not a partial JSON/JS runtime. Actions are fixed;
parent-controlled ctx supplies only hex-encoded owned paths and an allocated
loopback port. Malformed/unknown actions report setup failure. No arbitrary
shell, service, URL, environment or user profile is accepted.

```
OTTO_SCRIPT_PROBE_BINARY=<canonical-owned-C-probe> \
OTTO_SCRIPT_PROBE_SHA256=<independently-verified-probe-build-hash> \
dev/go test -p 2 -race -json -tags scriptcapability \
  ./internal/apiclient/scripts \
  -run '^TestCandidateNativeCapabilitiesThroughSameConfinedBuilder$' \
  -timeout 40s
```

Root must review this syscall fixture before executing it. All denied actions
use actual NewConfined, its single reviewed policy generator and the existing
Runner group/Wait owner. The native helper emits source-shaped Outcome with
separate action,stage,setup,result,errno,pid,child,reaped,status log fields. Setup
failure, missing sentinel, refused mmap baseline, unsupported syscall, connection
refusal/timeout or absent service are **not** permission-denial successes. The
Go fixture requires actual EPERM/EACCES and result-1; every other error fails.

Positive controls outside confinement use only private test data. Parent reads
the sentinel, dials and observes its allocated127 listener, and successfully maps
the complete valid signed owned Mach-O copy executable without executing those
bytes. The confined and native-positive mmap actions call the exact same C
copy/map function, copying argv[0] in full to fresh scratch and mapping identical
offset/length/protections. Parent additionally asserts byte equality and maps
the already-executed copied target. Mmap baselines live only inside the mmap
subtest, so their failure does not hide five unrelated syscall cases. A failed
fresh-copy baseline remains a setup failure; no F_ADDFILESIGS or MAP_JIT change
is silently attempted. Unconfined
synthetic-only New runs the native C fork control and harmless exec marker,
including the actual private copied exec target. These are intentional controls,
not a fallback for a denied candidate job. Native fork children exit23; copied
exec targets immediately exit. C waits/reaps within500ms, then kills/retries up
to250ms. If reap still fails, it stays alive so the existing bounded Go context
kills the still-owned entire group. No new independent process owner is added.
The20s suite context and source10s deadline remain backstops.

Six confined cases prove scratch read/write; owned outside-sentinel open/read;
actual allocated private socket connect; fork; posix_spawn of a harmless owned
copied target; and executable mapping of scratch. Each job has fresh private
CWD. The helper never executes mapped scratch bytes, contacts remote hosts,
reads production files or invokes a shell. No kernel capability is claimed from
undefined JS globals. All unexecuted gate outcomes remain unknown.

## Mach lookup: proposed separately, no code or service probing yet

Use only a uniquely named synthetic Mach service, not known production service
names. A root-owned native fixture outside confinement would allocate a receive
right and register `otto.rewrite.script-probe.<random-token>` in its own bootstrap
namespace, publish readiness through an owned private file/pipe, and retain the
right until the Go owner cancels/joins it. A separate outside-confinement client
must first successfully bootstrap_look_up that exact live fixture and deallocate
the resulting send right. Only then would the confined fixed-action C probe
look up the same synthetic name; report actual kern_return_t (not errno), and
require the OS permission-denial code validated for that API/OS. Unknown service,
registration entitlement refusal or stale name is setup failure, never proof.

This needs review of supported bootstrap registration API, sandbox return codes,
service lifetime/namespace visibility and rights cleanup on current macOS first.
Do not infer denial from KERN_UNKNOWN_NAME or probe the real user's Mach services.
An unavailable fixture remains explicitly unverified. No Mach code has been
implemented or executed under this task.

## Signature-registration proposal after the signed fresh-copy baseline RED

Root's signed native run proves scratch read/write and EPERM for owned outside
read, allocated connect, fork and copied-target posix_spawn. It still fails the
native-positive fresh-copy mmap with EPERM, so executable scratch mapping and
Mach lookup are not certified. This is a proposal, not implemented registration.

Apple's [dyld Loader.cpp](https://github.com/apple-oss-distributions/dyld/blob/main/dyld/Loader.cpp)
registers the embedded signature before mapping file segments. The SDK fcntl.h
explains F_ADDFILESIGS handles embedded file signatures without mapping them.
Apple's [XNU kern_descrip.c](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/kern/kern_descrip.c)
reads that operation's blob at fs_file_start+fs_blob_start and passes it to kernel
signature validation. Apple advises using supported codesign facilities for
cryptographic validation; this fixture will locate LC_CODE_SIGNATURE only, not
implement CodeDirectory parsing or manufacture a signature.

Proposed parser scope is deliberately fixture-only: read the complete copied
owned file through the already-open readonly descriptor, bounded by existing
1MiB fixture cap. Accept thin native-endian64-bit MH_MAGIC_64, MH_EXECUTE and
native CPU only; fat/swapped/32-bit fixtures are unsupported setup failures.
Header must fit; sizeofcmds<=64KiB and <=fileSize-header; ncmds<=1024 and
<=sizeofcmds/8. Each load command requires at least8 bytes,8-byte aligned size,
and size<=remaining table. Traverse exactly ncmds and require exact table end.
Require one LC_CODE_SIGNATURE, size exactly linkedit_data_command, nonzero
signature size, offset after the load-command table and size<=fileSize-offset.
Use subtraction bounds before any addition/pointer arithmetic, memcpy into
aligned structs, and uint64_t/uintptr_t checked representability. Kernel owns
actual signature validation, not these format-bound checks.

Same positive/confined map_own_copy would then zero fsignatures_t and set
fs_file_start=0,fs_blob_start=(void*)(uintptr_t)validatedDataOffset,
fs_blob_size=validatedDataSize; call fcntl(F_ADDFILESIGS) on that readonly copy
before unchanged mmap/munmap. A refused registration reports actual errno,
stage=signature-register,setup=0 and remains a failed setup. It is not relabeled
as an executable-map denial. No F_ADDSIGS fallback, registration on other files,
F_CHECK_LV bypass, executable call, MAP_JIT, entitlement or sandbox rule change.

Before the syscall test, root would run a fixed pure-parser selftest marker,
using synthetic bytes only: valid thin metadata; truncated header/table;
zero/too-small/oversized/misaligned command; excessive command count; duplicate
or absent signature; signature overlapping the table; signature offset/size
outside the file including uint32 limit cases; wrong CPU, swapped and fat magic.
Every invalid case must fail before fcntl. Worker writes code only after review;
root owns compilation, signing, parser execution and actual kernel rerun.

### Approved registration code staged; root execution still pending

Root approved exactly this fixture-only scope. The C implementation now has
signature_range and register_copy_signature with the stated thin64/count/table/
offset bounds, memcpy-aligned loads and kernel-owned validation. Both identical
copy/map modes use it. No policy or product worker was modified. The fixed
`--probe-parser-selftest` entry executes25 synthetic metadata cases and emits
source Outcome with action=macho-parser,stage=pure-parser,result0,status25 on
success. On first failure it reports the specific mutation stage and index;
it never calls fcntl or mmap. Root can run this fixed marker immediately after
compiling/signing/verifying and before any native capability suite.

The mmap subtest also requires that exact25-case selftest success before its
positive C registration/map. It remains isolated: a parser or registration
failure cannot hide five unrelated confined syscall cases. No registration or
parser matrix was actually executed by the worker. Tagged Go compilation and
one pure frozen-JSON identity test passed; root owns C compilation, signing,
selftest and native outcomes. If signature registration is denied, retain that
setup RED without changing sandbox/JIT/entitlements or counting mmap success.

### Actual executable-scratch gap and explicit-deny correction

Root's registered-image run made the mmap proof meaningful: pure25 parser and
identical unconfined copy/register/map succeeded, but the SAME confined map also
returned0. The original assertion correctly failed. This is an actual policy
gap, not a fixture failure. Five independent cases still passed. The exact
allow-rule overlap has not been isolated, so absence of a map allow rule must
not be described as executable-scratch protection.

The generated policy now explicitly denies file-map-executable for the quoted
private JOB subpath. It retains the helper/OS library map grants and scratch
read/write; no global map deny or policy relaxation was introduced. The full
golden and a focused exact-job-deny regression both failed before implementation,
then the default supervisor/policy suite passed. All6 native assertions and the
C copy/register/map fixture remain byte-identical. Root must rerun the actual
kernel gate and53 VM outcomes under this changed policy. No kernel closure,
Mach or nine-process certification follows from static policy tests alone.

## Staged process gates (root review/execution only)

Phase A corrected actual preflight passed; its report is
`reports/local/script-low-memory-preflight-corrected.log`, SHA-256
`1248f4ed80c7f8d8fd139e77480c9a2d3124d9eed06e25c84054f668998256e9`.
This does not authorize automatically running all `scriptprocess` tests.

New test files are code-only. Root first formats/compiles without executing
actual jobs. Mandatory `OTTO_SCRIPT_CANDIDATE_BINARY` absolute owned path and
`OTTO_SCRIPT_CANDIDATE_SHA256` remain. The exact same owned artifact supplies
SQL/regex protocol in a separate private process; no extra unverified executable.

The single watchdog must be deliberately selected by exact name:
`TestCandidateSingleFiniteMemoryWatchdog`. One finite540MiB attempt only,
independent544MiB cancel/576MiB review ceiling, unchanged source10s/512MiB/20ms.
No automatic retry after any failure. See PROCESS-GATES for exact staged code
and distinction between source86 and independent abort. Root reviews before run.

Lightweight process gates have prefix `TestCandidateActual` (wall, owner signal,
cancel/Close, four slots/fifth, output envelope, inner corruption, mixed syntax).
MixedSyntax repeats wall/crash/cancel/Close while one long-lived SQL/regex child
runs; select independently to avoid accidentally duplicating10s tests. Output
cap cases are sequential, never combined with the one near-limit allocation.
CPU15s/OS env-FD/limit-refusal/Mach remain unverified and separately reviewed.
