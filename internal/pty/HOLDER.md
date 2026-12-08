# Detached PTY holder and session integration seam

Source: pinned `1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-pty/src/{holder.rs,held.rs,lib.rs}`. The library is implemented;
actual daemon helper dispatch and session-manager composition are separate gates.
No production daemon, profile, workspace or agent CLI was used in verification.

## Public integration API

- `NewHolderConfig(dir, HolderLauncher{Program, Args})` sets the source 24-hour
  orphan TTL and 10-minute exit linger. `HolderConfigForDataDir` prefers
  `<data>/pty-holders`, then the raw-path FNV32 temporary-directory fallback,
  retaining the source 100-byte socket-path bound. `EnsureDir` creates/chmods
  0700 and checks ownership; holder sockets are 0600. `Sockets` sorts paths.
- `SpawnHeld(config, CommandSpec, cols, rows, meta)` launches the configured
  executable in a fresh Unix session, sends its request on stdin, recognizes
  READY/ERROR amid test-harness noise and attaches. A goroutine reaps that
  process while its launcher lives. Request data never appears in argv.
- `RunHolderFromStdin()` is the explicit helper entry point and returns the
  process exit code. It rejects absent `OTTO_PTY_HOLDER` before reading stdin,
  then reads/validates the launch request, opens its private socket, starts a
  real local PTY with its unused raw ring disabled, prints READY, redirects
  process stdio to /dev/null and serves until source lifecycle rules permit
  exit. Normal daemon boot must not infer helper mode from this marker alone.
- `Adopt(socket)` returns the same running child through a new owning Handle
  and fresh SpawnSeq, with real screen/history/search state and a backdated
  last-output clock. A dead-on-arrival holder's exit is visible before return.
  `AdoptError` distinguishes stale, incompatible major (including HolderInfo)
  and failed handshake. Stale socket removal follows confirmed ENOENT/refusal.
- `Handle.Holder`, `HolderSocket`, `Detach`, `Close` distinguish held/local
  ownership. Explicit Close replaces Rust Drop. A detached Close only releases
  the connection, preserving the holder/child for adoption. `DetachAllOnClose`
  is the source process-wide one-way shutdown latch; call before manager maps
  are torn down when the daemon is restarting. An owning Close requests kill
  and release, then closes its connection. `TerminateHolder` uses only frozen
  frames to end holders of any protocol major; `waitHolderGone` confirms that
  nobody still listens before declaring a fallback termination complete.

## Protocol and runtime invariants

Protocol major 1, minor 2, source build label `otto-pty 0.2.0`. Header is one
kind byte plus a big-endian u32 length; payload limit is 64 MiB. Frozen frames
are HELLO (01), HELLO_ACK (02), RELEASE (7e), KILL (7f). SNAPSHOT (03) prefixes
source-formatted history/screen with big-endian u16 columns and rows. OUTPUT
(04), EXITED (05), SUPERSEDED (06), INPUT (10), INPUT_ACK (11), RESIZE (12), and
HISTORY_CAP (13) retain source layouts. Unknown additive kinds are ignored.

CommandSpec preserves required strings/vectors, ordered duplicate environment
pairs, exact two-element tuples and optional cwd. Empty vectors serialize as
arrays, never null. Shared serdejson validation preserves source struct map/
sequence handling, required/default/nullable fields, known-field duplicate
rejection and unknown-field compatibility. Integer widths are validated.
Explicit empty/invalid SHELL values survive as the source environment merge
does; absent SHELL receives the real-UID passwd default with /bin/sh fallback.
The libc lookup is reentrant and validates UTF8/executability.

The source holder owns one real child and one active client generation. New
claims supersede old viewers without falsely reporting child exit or allowing
old ownership cleanup to kill the new owner's child. Controls begin reading
before the potentially blocked SNAPSHOT write. Final EXITED shares a one-second
budget between accepted-input completion and PTY-reader drain, forwarding real
output and settled ACKs before exit; stuck writes gain no success ACK. Ending
clients drain frozen controls for up to 500 ms so a KILL/RELEASE already sent
is not lost to an output failure. Disconnected/superseded queued work stops.

Held writes use the same bounded PTY input queue and writer-time revocation.
One INPUT contains an increasing u64 sequence and at most 1 MiB of data; success
means its matching ACK confirmed actual TTY write completion. A fully sent
frame with lost ACK reports Conflict: delivery unknown, check the terminal
before resending. A frame not fully sent reports a retry-safe reset; both
classes preserve the writer for later jobs. Partial frame writes poison and
close that connection before any subsequent frame can be misinterpreted.

Reconnect makes up to ten attempts, 300 ms apart, verifies holder/child identity,
rebuilds the real mirror and sends screen-only live resync. A maybe-alive,
unreachable holder is terminated and confirmed gone before reporting exit;
otherwise supervision retries after five seconds. Kill/release failures start
at most one detached fallback, retrying three rounds, and requests are replayed
on every successful reconnect. First confirmed exit code wins. HISTORY_CAP is
sent to the authoritative holder, retries after failed send, and is verified
by readoption rather than merely inspecting the daemon mirror.

Unbounded source INPUT/ACK queues preserve every accepted message and register
empty checks/wait notifications under one mutex. The regression reproduced a
lost wake in nine of ten runs before the fix, then passed all ten with race
detection. Already-canceled consumers do not take another queued input job.

## Verification and remaining gates

Tests use explicitly selected, internally marked Go test-binary re-execution,
private temporary sockets/CWDs and /bin/sh fixtures. Coverage includes real
same-child detach/adopt and history, supersession, dead-on-arrival final output,
cross-major frozen control, stale sockets/privacy/path limits, delayed input
completion vs exit, failed/stuck/disconnected writers, controls during blocked
snapshot transmission, fallback termination, lost-ACK classification, queue
survival, history-cap readoption, and missing-SHELL environment behavior.

Observed final own-package commands:

- `GOMAXPROCS=2 GOTOOLCHAIN=auto go test -p 2 -race ./internal/pty/...` — PASS,
  PTY 10.950 seconds; VT cached from its exact 56-case source oracle and exhaustive
  1,114,112-code-point width comparison.
- Focused unbounded-queue/cancellation race tests with `-count=10` — PASS,
  1.821 seconds after observed semantic failures.
- `CGO_ENABLED=0 GOMAXPROCS=2 GOTOOLCHAIN=auto go test -p 2 ./internal/pty/...` —
  PASS, PTY 0.269 seconds; VT cached. Spawn/adopt fail before process side effects
  without the required non-reaping exit observer.

Daemon `pty-holder` dispatch remains deliberately unactivated in this package's
changes; the coordinator owns its explicit pre-state dispatch and integration
check. Session manager adoption policy, trust/authority, attached-viewer and
size ownership, idle parking, snip history and actual agent CLI execution are
not implemented by this primitive. OS packaging/signing, real daemon restart,
large-session performance and full repository gates remain coordinator owned.
