# PTY plumbing

Source: pinned snapshot `1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-pty/src/{lib.rs,ring.rs,input_authority.rs,echo.rs}`.
This package implements local and held Unix PTY plumbing, the source emulator
and coherent mirror. Daemon/session composition remains a separate gate.

## Implemented source behavior

- Restore grid defaults 80×24, restore bounds 20–500×5–200, independent fallback;
  live resize 2–500×2–300, exact invalid error; invalid spawn grid falls back as
  a pair. Same-size resize avoids the ioctl and SIGWINCH.
- Separate `openpty: …` and `spawn <program>: …` error stages. Executable
  lookup uses the final child PATH and selected CWD, including empty/relative
  PATH entries, explicit ./ and ../ program paths, and executable/directory
  checks. A valid requested CWD wins; absent/invalid CWD falls back to the child
  HOME, then the account home. Dot/symlink components are retained for physical
  OS resolution instead of being erased by lexical filepath cleaning. Native
  OS error text follows Go/the host platform.
- Real controlling Unix terminal, fresh process session, source environment
  inheritance/default/override precedence and inherited holder-marker removal.
  Uses `github.com/creack/pty` v1.1.24 and x/sys v0.49.0. The master descriptor
  is duplicated CLOEXEC and nonblocking before wrapping in a pollable os.File,
  allowing close to unblock concurrent terminal reads/writes.
- Raw output reads up to 64 KiB and publishes owned chunks at most 8192 bytes.
  Broadcast has capacity 1024, no replay, no producer waiting, explicit skipped
  chunk counts for lagged receivers. Receiver EOF is distinct from PTY-reader
  EOF: subscriptions stay open until explicit close. Returned slices are copies
  so Go callers cannot mutate another subscriber's output.
- Raw scrollback defaults 10000 lines/2 MiB; whole-line eviction, bounded last
  partial line, logical dropped prefix with amortized compaction, disabled ring,
  immutable copy-on-write snapshots. Search strips source ANSI sequences, uses
  source Unicode lowercase with expansion/final-sigma context, then ASCII-byte
  matching for ASCII needles and Unicode matching otherwise. It returns the
  newest matching limit in retained line order with zero-based indexes, and scans outside the process ring mutex.
- Input queue capacity 256. Sync writes wait for enqueue and actual completion;
  async writes fail immediately when full, report the source timeout error and
  retain timed-out jobs. Context cancellation also does not retract queued jobs.
  Authorization is rechecked by the writer before every at-most-256-byte chunk
  and every partial write; revoked jobs report Forbidden and do not kill the
  queue. Other writer errors close the queue. Successful jobs stamp echo latency;
  earliest unanswered input wins and EWMA uses source integer one-eighth decay.
- Monotonic incarnation sequence, uptime and last-output clock; retained exit
  result; signal exits map to portable-pty's code 1. Child observation is a
  blocking `waitid(WEXITED|WNOWAIT)` with EINTR retry. Observation marks exited
  under the same mutex as process-group signaling, before Go reaps the child.
  Kill captures the terminal foreground group and sends HUP immediately, TERM
  after 2 seconds, then KILL after 2 more, stopping upon observed exit. It never
  signals a previously reaped PID. `siginfo_t` stays entirely inside a small C
  wrapper to avoid Darwin/Linux structure-layout assumptions.

## Explicit differences and pending work

Go owners must call `Handle.Close` (normally with defer) to release the PTY and
kill its child. There is deliberately no nondeterministic garbage-collection
replacement for Rust's deterministic Drop. Callers must not copy a Handle by
value; all public constructors return its owning pointer.

Darwin/Linux builds without CGO refuse Spawn with ErrUnsupportedRuntime before
opening a terminal or starting a child. They do not emulate the observation with
polling or a reaped Process.Wait, which would reopen the PID-reuse race. Native
PTY tests require CGO; a separate no-CGO test proves the early refusal. Other OS
runtimes remain unsupported rather than silently providing different semantics.

The source's patched vt100 emulator is ported under `vt/`, retaining MIT
provenance and all five Otto history/reflow patches. The coordinator observed
race/oracle GREEN in 1.556 seconds for 56 exact source fixtures and exhaustive
per-rune widths across 1,114,112 code points. See `vt/PORT.md` and `vt/PLAN.md`.
The latest stable x/ansi v0.11.9 was registry-verified and enabled by the
coordinator as tokenizer only; x/vt remains unused.

The real mirror is now integrated into local output: parser update and output
publication share one mutex; immutable capture and new subscription happen
under that mutex; formatting runs outside it, and raw-ring allocation runs
only after releasing it. Source initial-adoption/resync behavior, backdating,
history caps/memory stats, and emulator-first resize with guarded rollback are
implemented. Source barrier/history/reset/cap/clock and real PTY handover tests
have observed compilation RED and full integration race GREEN: package pty
3.802 seconds, package vt 1.472 seconds, with bounded own-package verification.

The detached holder and held backend are implemented with source protocol,
strict CommandSpec/holder JSON, actual TTY ACKs, private sockets, ownership,
reconnect/confirmed termination and authoritative history caps. Missing SHELL
gets the source account default; explicit invalid/empty values are retained.
See `HOLDER.md` for public APIs, exact protocol/lifecycle rules and evidence.

Daemon helper dispatch and session-manager composition remain pending. Viewer/
size ownership, authority, idle parking, snip history integration and actual
agent CLI execution belong to that manager gate. No user CLI or production
state was opened during package development.

## Verification

Coordinator observed the initial red compilation for the tests (undefined
Handle, ResolveGrid, ValidateResize, ClampLiveGrid, NewRing, SearchLines, etc.).
Tests use disposable CWDs and `/bin/sh` fixtures for terminal I/O, resize, real
exit codes, environment precedence, kill escalation and authorization. Primitive
tests cover raw-ring retention and snapshot isolation, ANSI/Unicode search,
partial writes/revocation, queue backpressure/retained timeouts, and echo EWMA.
The coordinator initially owned verification, then authorized bounded own-package
Go checks. It observed
`go test -race ./internal/pty` pass in 3.437s for the real runtime and primitive
fixtures. The coordinator then observed semantic RED for the source-prefix and child-PATH/
HOME-fallback regressions; the stage split and lookup/fallback fix are now
verified in the final full race pass. It additionally observed seven semantic RED failures for
ASCII-byte/Unicode-lowercase search and physical symlink-parent CWD; the bounded
fixes preserve source branch selection and defer path interpretation to the OS.
The coordinator observed final `go test -race ./internal/pty` GREEN in 3.528s
and `CGO_ENABLED=0 go test ./internal/pty` GREEN in 0.235s.

After source VT and mirror verification, the actual holder wire/runtime suite
was developed from observed RED. Semantic regressions caught missing account-
shell default, queue lost wakes/canceled consumption and authoritative holder
history-cap forwarding. Final authorized own-package race GREEN: PTY 10.950
seconds, VT cached; no-CGO GREEN: PTY 0.269 seconds, VT cached. See HOLDER.md.
