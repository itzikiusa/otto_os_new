# Go-only script runtime candidate plan

Requested outcome: application builds must not require a Rust compiler. Preserve
all53 frozen source outcomes and actual six kernel gates; do not switch engines,
relax checks or fake an implementation merely to remove a build dependency.
This document changes no manifest, production selector, fixture or engine. The
existing proven Boa artifact remains evidence, not proof for a Go replacement.
SQL/regex Rust-compiler removal is a separate root-owned dependency task.

## Candidate direction and primary-source risks

Evaluate pure-Go Goja first, with Sobek as a separately measured fork alternative.
[Goja's maintained README](https://github.com/dop251/goja/blob/master/README.md)
describes a pure-Go implementation, Go1.26 minimum and ES5.1 plus later features,
with documented JSON UTF-16 and Date caveats. Its standard library does not add
Node timers automatically. These facts justify an experiment, not equivalent
full modern ECMAScript or source diagnostics. Current official dependency version
must be resolved/pinned by root. The official
[pkg.go.dev version listing](https://pkg.go.dev/github.com/dop251/goja?tab=versions)
currently lists v0.0.0-20261022125820-07c4b9d6265b (2026-10-22) and other
pseudo-versions. This is an exact candidate commit, not a numbered stable release
or a guarantee that the listing equals a fresh proxy @latest resolution. A
pseudo-version encodes commit time/hash; reproducibility and checksum verification
do not by themselves establish upstream release stability or semantic parity.
Root must re-resolve via the official module proxy/sumdb and explicitly document
any supported-pseudo-version exception to the repository's numbered-stable rule
before a manifest change. Do not rename it a tagged release or fabricate a
version. If the rule remains absolute, this candidate is not selectable until a
suitable numbered release exists or another fully equivalent candidate is proven.

[Sobek's README](https://github.com/grafana/sobek/blob/main/README.md) identifies
it as a Goja fork and calls its ESM support experimental; its JSON/Date caveats
remain documented. Source Otto does not need a new ESM/Node/event-loop surface,
so that addition alone is not a parity advantage. Compare exact pinned forks,
maintenance/security provenance, capabilities and resource cost. Otto's older
pure-Go interpreter is not an acceptable fallback without actual modern-syntax
parity. C/C++ engine bindings remove Rust but do not satisfy a pure-Go engine
choice and add a separate toolchain/distribution assessment; no binding is chosen.

Goja [runtime.go](https://github.com/dop251/goja/blob/master/runtime.go) drains
queued jobs when returning normally to the host. Source Boa eval does not drain
jobs. This may affect completion/CPU or queued hostile work even if the snapshot
serialized by the epilogue masks a difference in the existing promise case.
It is a source-backed risk, not an unexecuted assertion that a given53 row fails.
No claim of Goja/Sobek53 equivalence has been measured in this task.

## Preserve execution architecture

Prefer a tiny standalone Go script-child command importing only a leaf runtime
adapter/protocol/resource code. Dispatch the literal apiclient-script before any
service/DB/CLI/provider setup. This avoids unrelated daemon package init behavior
in untrusted children; it adds no persistent VM or another daemon. Root owns its
command/composition/manifest and packaging, including both macOS architectures.
Parent injects that signed absolute owned executable through unchanged
NewConfined. Fresh child per job, global four slots, source10s wall/32MiB output,
empty env, fresh private CWD, explicit executable-scratch deny and existing sole
kill/Wait owner stay mandatory. No host process/require/fs/fetch/network/timers,
Go reflection objects, state handles, callbacks or credentials are exposed to JS.

Inside the child, use the byte-exact source context-string construction,
PRELUDE/PRE_PM/POST_PM/user-function/epilogue. Preserve one real ECMAScript runtime
per process, raw ordered JSON semantics, source ToString/escaped UTF-16 handling,
strict inner RawOutcome conversion and source Outcome serialization. Do not
replace pm with ad-hoc Go methods or transpile only the observed syntax subset.
Blank pre/post bypass remains parent behavior. Source UI script limits remain
separate from server-side limits; do not merge them.

Child applies source best-effort CPU15/DATA512MiB at its earliest entry, retains
20ms512MiB peak-RSS watchdog/exit86 and honest refusal evidence, then starts VM.
Go initialization happens before main; measure that startup window explicitly.
Go GC memory hints are not a replacement for RSS enforcement or kill/reap.
Runtime interrupts may complement parent cancellation, but cannot stand in for
source accumulated per-call-frame1M loop counter and recursion512 behavior. No VM/runtime code is imported into
the parent just to make interruption convenient.

## Required capability/equivalence work, never output masking

1. Resolve exact upstream pin/checksums/features with root. Add a code-only
   candidate adapter in an isolated branch/path; compile with Go only. Root runs
   the same NewConfined53 harness with mandatory artifact SHA. Retain every full
   mismatch without normalizing diagnostics, changing expected outcomes, dropping
   tests, routing cases to Boa or recognizing fixture code to return canned data.
2. Classify actual differences: modern grammar/BigInt/regex/Unicode, escaped and
   lone surrogate input/output, JSON numbers/key order/undefined/cycles, exact
   thrown and parser/runtime errors, recursion and accumulated per-call-frame loop limits, promise/async
   completion, source Temporal/default builtins and absence of Intl/host APIs.
   Missing source capabilities remain blocking. A typeof placeholder for Temporal
   is not an implementation. All source-exposed Temporal behavior must work;
   full standards polyfills need independent compatibility/cost review.
3. Any compatibility change must implement a general source behavior and have
   additional source-derived acceptance/rejection/edge fixtures beyond the53.
   Source diagnostics are part of current goldens: no string cleanup/regex error
   mapping to force green. If engine/parser semantics differ, propose a maintained
   bounded patch/real implementation with proof, not a hidden fallback. Runtime
   instrumentation must cover nested loops, eval/Function-created code and correct
   positions; do not break syntax errors or grant user code an instrumentation
   escape. Root reviews any fork before adoption.
4. Retain the frozen53 source identity, existing107 supervisor/policy tests and
   actual six syscall tests. Repeat all61 source/kernel events against the new
   owned helper. Kernel C fixture's positive control stays separate; signature
   registration/explicit scratch deny remain unchanged. Dynamic import/Function,
   pending promise loops and module-loader capabilities get supplemental probes,
   never fake globals or broad sandbox grants.
5. Run approved actual process gates: independent low-memory safety preflight,
   then only separately approved single watchdog attempt; actual10s, crash,
   cancel/Close, four lightweight children/queued fifth, output cap, protocol and
   same SQL/regex PID survival. No new compiler/runtime is accepted merely because
   some53 cases pass. Mach and best-effort limit observations stay honest.

## Resource/build decision gate

Before selecting Goja/Sobek, root measures dependency setup separately, cold/
unchanged/single-edit whole build+non-E2E verification, peak/retained cache bytes,
compressed/unpacked signed two-architecture distribution delta, spawn/outcome
p50/p95, daemon idle unchanged by child-only import, one/four child RSS/CPU,
watchdog/cancel/reap overshoot and post-reap memory. Compare exact same source
jobs/toolchain profiles; do not infer resource targets from README claims.

The ordinary application build must be tested in an environment without rustc/
cargo on PATH (no invoking an installed source daemon). Go compiler/dependency
provenance must suffice for this script helper; native Wails/SDK tooling is
reported separately. Root audits remaining SQL/regex/build-script links so a
Go script migration alone is not falsely called removal of every Rust build
requirement. Source oracle artifacts may remain development evidence without
being app-build dependencies; any temporary prebuilt production dependency
requires a separate explicit root/user architecture decision.

No engine was selected or executed, no dependency installed, and no existing
acceptance threshold was changed by this plan. Root approval of the experiment
and exact pin is the next implementation gate. Preserve the currently proven
reference behavior while the Go candidate remains incomplete.

## Observed loop-counter correction

The frozen source comment calls the bound per loop, but Boa0.22
`vm/opcode/iteration/loop_ops.rs` increments
`context.vm.frame_mut().loop_iteration_count`; the field starts at zero for
each new call frame (`vm/call_frame/mod.rs`). Sequential/nested loops in one
frame accumulate against that frame's bound. Root's actual low-memory
preflight diagnostic reached RuntimeLimitError before600ms warmup with stable
RSS, proving the earlier timing fixture was unsuitable. A Go candidate must
preserve the actual frame semantics and source errors, not the inaccurate
comment. Additional different-frame/same-frame fixtures are required before
claiming equivalence; the original53 source corpus is unchanged.
