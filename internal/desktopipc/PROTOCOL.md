# Installed desktop identity channel

This is a rewrite composition adaptation, not an existing Rust wire contract.
It establishes a live kernel-authenticated process association. It does not
register a telemetry host, grant consent, select telemetry mode, or replace native
capture. No collector, native hostreceipt, application, or launchd integration is
part of this package.

## Composition and authority

The daemon calls `Listen` with a captured absolute private socket path, its UID,
the actual shared `processidentity.Inspector`, and a root-selected desktop
executable path plus SHA256. The desktop calls `Connect` with the corresponding
selected daemon artifact. Neither side accepts a PID, executable selector, JSON
receipt, or page argument from the peer. Darwin obtains PID and UID from
`LOCAL_PEERPID` and `LOCAL_PEERCRED`; Linux uses `SO_PEERCRED`.

Both sides verify actual Inspector birth/executable/UID before and after checking
the pinned selected artifact. The artifact descriptor remains open until its
owner joins; subsequent server leases recheck live identity, selected inode,
size, mode, mtime and ctime. Explicit path aliases retain operating-system path
semantics. No workspace or user-folder restriction is added.

The selected parent directory must belong to the owner and have mode0700; the
socket is mode0600. Existing directories are not chmodded. A regular owner-only
nofollow lockfile and nonblocking exclusive flock serialize cooperating endpoint
owners. Existing regular files, symlinks and foreign permissions are refused.
Only an unchanged owner-private stale socket with a refused connection may be
reclaimed under the lock. Cleanup only unlinks the socket inode actually created.
The private directory and lockfile remain after shutdown.

## Version1 transport frames

All integers are big-endian. The server writes42 bytes: ASCII `OTTO-IPC`, uint16
version1, then32 cryptographically random challenge bytes. The client writes42
bytes: ASCII `OTTO-HST`, version1 and the identical challenge. The server writes10
bytes: ASCII `OTTO-ACK` and version1. Each frame is read into a fixed-size buffer;
wrong magic/version/challenge and truncation fail. Handshakes have a five-second
budget further bounded by caller cancellation/deadline. Any subsequent byte or
EOF revokes the connection. There are no extensible payload or PID fields.

**ACK confirms this transport handshake only.** It does not confirm collector
admission or successful native telemetry registration. The separately selected admission mode below uses its own response; consumers
must not infer registration from `Connect` succeeding.

## Ownership and revocation

`Server.Accept` issues an opaque `VerifiedPeer`. Its zero value grants nothing;
JSON serialization and deserialization fail, including value copies. Only
`Acquire(ctx, sameInspector)` issues a lease after another live identity check.
A consumer must hold that lease across its entire sampling operation and use
`Lease.Context()` for revocation. Identity access returns a defensive copy.
Copied leases share one idempotent release operation.

EOF, explicit close or owner cancellation immediately fences admission and
cancels lease contexts. `Done` indicates revocation; `ShutdownComplete` indicates
that monitors and all admitted leases have joined. Close deadlines may expire
while an owner remains reachable; callers may release work and retry Close.
Server shutdown joins accepts, handshakes, its cancellation watcher, connection
monitors and leases before releasing endpoint ownership or artifact descriptors.
Client shutdown joins its read monitor and cancellation callback. Callers must
close/join this owner before the borrowed Inspector or surrounding daemon state.

## Limits of the association

This is not code-signature validation or an attestation of mapped executable
pages. It associates kernel PID/UID and actual Inspector birth/executable facts
with a presently unchanged selected artifact. It does not defend against a
malicious process already able to mutate its same-UID owner-private environment.
Linux implementation is present but not executed in the author's Darwin gate.
Actual Cocoa executable identity, WebKit cohort discovery, collector consent,
source NativePending behavior, signing and installed startup remain separate
integration obligations. Existing telemetry classification must be reused rather
than duplicated here.


## Explicit collector admission mode

The default `Options.Mode=TransportOnly` retains the old wire behavior and
`Server.Accept`/`Connect` APIs. Explicit `CollectorAdmission` permits only
`AcceptPending`. It performs the same actual kernel/executable challenge but
withholds the last response. Its opaque PendingPeer exposes only the already
verified Go peer for actual collector admission. The original five-second
handshake deadline, original Accept cancellation and peer EOF still apply while
pending. Unknown modes are rejected without construction effects.

The concrete collector `Service.AdmitDesktopPeer` calls actual
`RegisterDesktopPeer` first. Only then does `ConfirmAdmission` revalidate the
peer and selected artifact and write the distinct fixed10-byte `OTTO-REG` plus
uint16 version1 response. `ConnectRegistered` expects exactly this response;
it rejects `OTTO-ACK`. Ordinary `Connect` expects only the old transport ACK.
There is no downgrade, PID, receipt, JSON, variable status body or peer-selected
capability. Consent remains the existing collector policy.

Pending cancellation/Close aborts the wire and joins its peer/leases. Confirmation
atomically hands off the live connection and joins its pending watcher; afterward
PendingPeer.Close does not close the handed-off peer. Root must retain/close the
actual registration and peer connection owner. The transaction joins partial
registration and pending cleanup with an independent context even if its caller
cancels, preserving all error diagnostics. Server shutdown joins pending owners
before releasing endpoint/artifact authority. Admission constructors remain inert.

These Go component APIs do not capture a Cocoa host, select a deployed root,
install a job or mount the daemon listener. Root must start ConnectRegistered
only from genuine native lifetime capture and compose the actual shared sampler
and service. Installed startup's NativeTelemetry flag remains unavailable until
that client/server path is actually composed and tested.
