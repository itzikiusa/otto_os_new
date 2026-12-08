# Approved code-only owned-process and Mach fixture seams

Root alone compiles/signs/executes; no worker native/helper/VM or OOM repeat.
No production VM/module/limits/wire/Runner Options change. Existing six-native
C fixture and all assertions remain untouched. New fixed-action C fixture is a
private opt-in test artifact, never distributed as app authority.

## Actual environment and inherited sentinel descriptor

Use only PID delivered by private Runner.started, retained unreaped until every
probe joins. New C observer uses public Darwin KERN_PROCARGS2 bounded1MiB,
PROC_PIDLISTFDS max4096 and PROC_PIDFDVNODEINFO device/inode metadata. Verify
actual executable image matches trusted expected owned artifact before claiming
VM observation; initial sandbox-exec image is not enough. No user process is
accepted from a Job/API. Observe only owned test child and expected synthetic
marker/sentinel, never enumerate system processes or print environment/argv/path
buffers. Observer reports strict booleans/counts/PID/setup/errno only. Refusal,
truncation, changed identity, missing field or cap exhaustion fails setup.

Positive control uses existing synthetic Runner process owner, not a second
custom Wait implementation: fixed positive child opens private sentinel,
clears close-on-exec for that FD, and self-execs SAME explicitly owned helper
with exactly one synthetic marker environment entry. Same PID remains owned;
fixed hold mode keeps marker/descriptor visible. Positive observer must find
both and matching image. Parent then cancels original context and confirms sole
Wait/reap. Fresh actual NewConfined VM launched from parent with synthetic marker
and sentinel open must match candidate image, show no marker/no sentinelFD;
all parent descriptors/profiles remain private. Parent's marker is synthetic,
never printed; only boolean matching is recorded. Source Env=[]/ExtraFiles=nil
remain unchanged. Monitor operations stop/join before Wait prevents PID reuse.
Every probe1s and target readiness2s; actual busy VM still has source10s bound.

Pure Go record decoder tests first: exact known schema, no unknown sensitive
fields, duplicate rejection, complete typed values, owned positive PID match,
fdcount0..4096, matches<=fdcount, setup success+errno0; null/overflow/trailing
record rejected. Positive and negative booleans must not be normalized. Pure C
selftests will cover truncated/invalid argc/NUL scan, empty environment,
positive marker, misleading argv marker, repeated/long entries, exact bounds,
input integer/hex overflow, wrong action and FD result truncation.

## Synthetic owned Mach lookup, not production services

Fresh128bit random otto.rewrite.script-probe.* name only. Existing synthetic
Runner owns native server process/Wait; server allocates receive/send rights,
registers owned name, publishes readiness in a private owned path and runs a
bounded nonce ping/stop loop. Outside positive client must lookup and exchange
nonce successfully before and after confined lookup. Negative client uses
actual NewConfined builder, no policy grants, same fixed-action artifact.
Strict kern_return_t and stage/setup are distinct from errno; no UNKNOWN_SERVICE
claim as denial. SDK bootstrap_register is deprecated: registration refusal,
namespace isolation or unsupported API is setup failure, never a passed negative.
Expected documented privilege refusal is BOOTSTRAP_NOT_PRIVILEGED1100;
BOOTSTRAP_UNKNOWN_SERVICE1102 remains failure unless separately reviewed evidence
proves a different OS denial convention. No existing service is queried.

Server must stop normally, unregister ONLY its own random name, deallocate all
rights and return structured cleanup status; positive lookup after cleanup must
find no owned service. Bounded cleanup failure/group-kill is a failed gate.
No duplicate custom process lifecycle, arbitrary PID signals or production
service names. Server+one client use two source slots, never four-VM admission
or output/OOM workloads concurrently. Native setup/ping/cleanup retain actual
return codes; strings/names/paths are not logged.

## Honest remaining limits

Source limit_child_resources ignores setrlimit return values. The actual VM does
not expose historical refusals; Darwin sibling proc APIs do not supply them.
Leave direct actual refusal observation pending. A separate same-syscall
fixture, if later approved, is not direct VM proof. No runtime diagnostic global,
new public script kind, source function refactor or hidden stderr channel is
proposed here. Optional15CPU-second gate is separately approved work, not part
of current actual10s wall or single watchdog evidence.

## Staged fixture/test checkpoint

Root observed missing decoder compile RED in
`reports/local/script-owned-inspection-parser-red.log`, SHA-256
`78dee8569396e605c0acf74c268a51bd41f9a65e046cc902a6e766521fb4899a`.
Worker then ran only approved pure Go checks: inspection decoder GREEN1.235s;
Mach missing-API RED then combined pure GREEN1.241s; opt-in-tag compilation with
only pure tests GREEN1.246s. Exact command/results are recorded in
`reports/local/script-private-inspection-mach-pure-observations.json`.
No C compiler/native helper/VM/OS probe was executed by the worker.

New `testdata/owned_process_probe.c` SHA-256 before root formatting/build:
`09b2b3f43ea4c02415fff6f03cc81f8a6d3192ede2cc17e01da10a69293e0afa`.
Root's direct --owned-selftest mode has18 args/job parser cases; not yet run.
Existing source process owner launches --owned-observe, whose fixed positive
mode self-execs same artifact with marker+FD, no second PID/Wait. Observer
protocol is a source Outcome containing one strict numeric/boolean metadata
record; no raw process buffers or paths. Optional gate exact name:
TestCandidateActualOwnedEnvironmentAndSentinelFD, tags
scriptprocess,scriptinspection. Explicit OTTO_SCRIPT_INSPECTOR_BINARY/SHA256
plus OTTO_SCRIPT_CANDIDATE_BINARY/SHA256 required. Watchdog is not selected.

New `testdata/owned_mach_probe.c` SHA-256:
`992353d59f89397b475cd93ce153fdcbd6ff9eca4d1a2967b67389bfcaeb4dc5`.
Root's direct --mach-selftest mode has5 parser cases; not yet run. Exact native
gate TestCandidateOwnedMachPositiveAndConfinedLookup, tags scriptprocess,
scriptmach, mandatory OTTO_SCRIPT_MACH_BINARY/SHA256. Source owner server
normal stop, two outside nonce pings, negative1100, cleanup and post-cleanup1102
are required; registration/rights/deprecated API refusal remains a real failure.
No fallback, grants or fake unknown-service success. Parent8s enclosing bound,
server4s/atmost16pings, each send/receive200ms (serverpoll100ms). Original six
native fixture assertions/source hashes are untouched.

Root serially compiles with warnings, signs/verifies and records each fresh
artifact SHA, executes pure native parser modes first, then reviews/selects
actual probes. No blanket actual tag run or OOM repeat. Go fixture files may
be formatted by coordinator before build; those authoring hashes are not frozen
source/provenance rebaselines. Source Context/limit hook and production owner
remain unchanged. Direct actual rlimit-refusal and optional CPU15s are pending.

## Root actual observer GREEN; Mach cleanup RED retained

Root compiled native fixtures and direct parser selftests18+5 passed. Actual
owned environment/FD gate GREEN package1.395s/test0.15s in
`reports/local/script-owned-inspection-actual.log`, SHA-256
`f8d1055695fa196eb6db1efdf3c6729f716a714b15284a3102d4d9a088272ae2`:
positive PID58049 markertrue/sentinel1, actual PID58067 markerfalse/sentinel0,
fdcount4; probe joined before target Wait, reap and next VM success. This is
actual owned metadata observation on that artifact, not raw user-state discovery.

Initial actual Mach run remains RED in
`reports/local/script-owned-mach-actual.log`, SHA-256
`6ea308bb165606127af0bc9922a3b7583b35113bfc533289d6352e30cb06c109`.
Server registered, two positive nonce pings and normal stop succeeded but
Cleanupfalse; kernel/register summary0 did not distinguish unregister vs destroy.
The diagnostic-only revision preserves all cleanup operations/assertions, adding
attempted booleans and raw status for unregister/destroy/senddeallocate. Negative
lookup/kernel and raw cleanup phases are logged BEFORE later fatal assertions,
without names/paths. Pure new-field missing-API RED then tagged pure Go GREEN
1.251s; no native rerun by worker. C diagnostic SHA-256
`489f78fd3bd17e427dfbf0c17570ee4b6e1bad9341cf0ba690dd044931021d19`.

Primary-source hypothesis only: Apple's historical
[bootstrap header](https://raw.githubusercontent.com/apple-oss-distributions/launchd/main/liblaunch/bootstrap.h)
describes null registration for inactive declared services and rejects active
bindings. Its [register handler](https://raw.githubusercontent.com/apple-oss-distributions/launchd/main/src/core.c)
checks active service before null handling, returning SERVICE_ACTIVE. Apple's
[CF teardown](https://raw.githubusercontent.com/apple-oss-distributions/CF/main/CFMessagePort.c)
drops owned send/receive refs. These historical sources do not prove current OS
behavior. Root must capture diagnostic return codes before selecting a cleanup
fix. Never call failed cleanup a passed negative or relax no-stale-service proof.
Source VM/policy remains unchanged; no OOM retry and no full-nine certification.

## Actual cleanup cause and source-correct staged teardown

Root's diagnostic actual RED is preserved in
reports/local/script-owned-mach-diagnostic-actual.log SHA-256
`b3709ec02ecb4f7ac875476f5a9b1646798b9baf649a194dcea8f8d73880b6cf`.
Confined lookup1100/kernel0/cleanuptrue/pingfalse, two outside pings and normal
stop were observed. The invalid null re-registration returned1101 NAME_IN_USE;
owned port destroy returned0. The whole Mach gate correctly remained failed.

Root approved a source-correct teardown matching the referenced CF model: release
only the send ref created by mach_port_insert_right and the owned receive ref
with mach_port_mod_refs(SEND,-1) then (RECEIVE,-1). No null register call occurs.
Diagnostic field deallocate means own send release; destroy means own receive
release. Each operation must be attempted and return0. Setup failure does not
release an uncreated send right. Existing cleanuptrue/stopped/two-ping/no-stale
assertions remain; an added pure validator rejects any failed/skipped release
or null re-registration even if a fixture incorrectly claims Cleanuptrue.

After server normal exit, actual owned-name lookup is bounded by its own2s
context and40samples/50ms spacing. Only a still-present successful lookup may
continue waiting for launchd's asynchronous dead-name cleanup. Final1102 unknown
service remains required; it never counts as sandbox denial. No arbitrary
service names/rights are touched. Source VM/limits/production remain unchanged.

Staged C SHA-256 `4007f84547fcbdecfe8178962ea1b0a93e9a14c5a4163c37e56528a6b60bd89f`;
Go opt-in SHA `45fe10f3b81419f965f22fcdd87fb60d49747e2e8a349f399b3f30a17850a56b`.
Pure missing-validator compile RED then combined tagged pure GREEN1.247s and
narrow bound/validator compile GREEN1.241s; commands retained in the private
pure-observations report. No native C compile/selftest/Mach/VM by worker. Root
must fresh compile/sign/verify/SHA/selftest and run the exact Mach gate once;
this is not a passing actual Mach claim. No OOM repeat.

## Root actual corrected Mach GREEN

Coordinator's corrected native parser selftest5/0 and exact Mach gate passed
package1.204s/test0.04s. Report
reports/local/script-owned-mach-corrected-actual-gate.log SHA-256
`d8983966d3f39816eca270d4e3c0143320cc4c61381e0d1fc0ddf6856196bfa8`;
owned35392-byte artifact SHA
`b4b458cadcf39d6bc56966cdd073f2035c1baf020c6e2ce0e390bc99cd3c9157`.
Before/after outside nonce pings succeeded; confined lookup1100/kernel0/pingfalse;
server stopped normally with2pings; owned send/receive releases attempted/code0,
no null re-registration; Cleanuptrue. Post-cleanup own-name lookup1102 on first
sample. Both earlier actual REDs remain. A preceding --timeout20s flag typo
failed before native execution and is not counted as a native attempt/pass.
No worker native execution or OOM repetition. This proves this synthetic Mach
boundary with actual positive controls and cleanup, not source rlimit-refusal,
optional CPU15s, whole-app resource or full nine-process certification.
