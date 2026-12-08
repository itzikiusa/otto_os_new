# Trusted installed-host IPC leaf

Root-approved rewrite composition adaptation; the source has no registration
wire protocol. No collector/hostreceipt/application edits in this leaf. Source
consent/config/NativePending and actual native capture remain mandatory future
consumer gates. No role/process-name classifier or WebKit cohort logic is copied.

Public plan: Artifact{Path,SHA256}; Listen(ctx,Options{SocketPath,OwnerUID,
TrustedExecutable,Inspector}) -> Server; Server.Accept(ctx) -> *VerifiedPeer;
Server.Close(ctx). Connect(ctx,ClientOptions{SocketPath,OwnerUID,
TrustedExecutable,Inspector}) -> *Client, verifying the actual daemon peer too.
All executable selectors and UID/socket facts come from trusted root composition,
never native JSON/page arguments or PATH. A caller can inspect no chosen PID.

Fixed-size binary control frames contain only magic/version/random32-byte
challenge/echo/accept, never PID/path/Receipt/JSON. Handshake5s deadline and caller
cancellation apply both directions. Unexpected trailing control bytes revoke.
Every identity is derived from the connected Unix socket's kernel PID+UID and
checked before/after with the same actual Inspector against a selected executable
whose bytes match explicit SHA256. Pin a regular executable descriptor and its
inode/change stamp after hashing; subsequent lease acquisition rechecks live
birth/executable/user and unchanged selected-file identity rather than repeatedly
hashing an entire desktop every sample. This is selected-file association, not
code-signing/release qualification or arbitrary process-name authority.

Parent directory must be owner-only0700 and sameUID, socket0600; do not chmod or
overwrite unrelated existing paths. Hold an owner-only nofollow regular lockfile
flock for server lifetime; stale socket reclamation only under that authority,
with same-inode checks, never unlink regular/symlink/unrelated socket changes.
No workspace restriction or ambient profile lookup is introduced.

VerifiedPeer has no public constructor/JSON fields (MarshalJSON explicitly fails).
Acquire(ctx,SAMEInspector) returns a private-issued Lease; readonly identity is
available only after revalidation; Release idempotently ends admitted work.
EOF/cancel immediately revokes new admission/Done, then joins existing leases.
Future collector adapter MUST hold a lease across its complete sampling operation,
not call Identity once then sample after releasing. No Receipt is serialized or
reissued from a payload PID. Client close cancels/joins its owned read loop.
Server close fences Accept, cancels/joins handshake/connection monitors/leases,
then closes artifact descriptor/removes only its exact socket and unlocks.

Tests first: protocol wrongversion/challenge/truncation/trailing/size bounds;
private actual same-process Unix/kernel/self-Inspector/artifact checks; wrong
artifact/inspector/permissions/unownedfiles; canceledaccept/handshake; held lease
EOF fence and Close join; stale socket and concurrent owner checks. No test
executes a child/provider/native app. Root alone later runs explicit finished
private child/native opt-in fixtures and collector integration, never an ambient
profile or installed launchd job.
