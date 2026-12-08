# Scoped verification

The source installed shell and daemon need an out-of-process identity boundary
because the rewrite's existing native `hostreceipt` is an opaque in-process
capability. This new internal protocol is an explicitly approved composition
adaptation. Source consent/configuration and native process discovery policies
are not implemented or modified by this leaf. See [PROTOCOL.md](PROTOCOL.md).

The normal suite contains21 top-level private component tests. They use actual
Darwin Unix socket peer credentials, the real self-process Inspector, and explicit
selected executable hashes. They cover both-direction authentication and
cancellation; malformed/truncated frames; private endpoint collisions, stale
reclaim and replacement-safe cleanup; selected artifact changes and wrong paths;
opaque serialization/deserialization; copied lease release; EOF and parent
cancellation fencing; held-work joining and concurrent close. No provider,
launchd, installed daemon, native UI or child is executed by this suite.

Tests were written before implementation. Observed failures included missing
APIs, cancellation callback double-stop deadlock, opaque value serialization and
copying live synchronization state, missing revocation context/join observation,
and JSON capability deserialization. Retained tests exercise the corrected
behavior. The final normal command executed by the author was:

```
GOMAXPROCS=2 dev/go test -race -p 2 -count=1 -timeout 30s ./internal/desktopipc
```

It passed (`otto/internal/desktopipc`,1.545s). The two explicit opt-in child entry
points skipped; those skips are not child-process or native evidence.

## Coordinator-only different-process proof

`child_probe_test.go` is physical and compiles on the normal graph. The author has
not executed its child opt-in. The coordinator can build a finished private test
artifact, record its SHA256, then run that exact selected artifact:

```
dev/go test -c -o /absolute/private/desktopipc-probe ./internal/desktopipc
OTTO_DESKTOPIPC_CHILD_PROBE=1 \
OTTO_DESKTOPIPC_CHILD_EXECUTABLE=/absolute/private/desktopipc-probe \
OTTO_DESKTOPIPC_CHILD_SHA256=<recorded-sha256> \
/absolute/private/desktopipc-probe \
  -test.run='^TestRootOwnedKernelPeerChild$' -test.count=1 -test.timeout=30s
```

The fixture creates its own private HOME/TMPDIR and Unix endpoint, supplies an
explicit environment without ambient PATH/provider credentials, authenticates
both finished executables, checks the actual different kernel PID/UID, and
kills/reaps only its owned child. A held lease proves cancellation and joining
are distinct. Even a future pass would establish different-process transport
identity, not collector registration, actual AppKit capture or installed startup.

No Rust oracle or build cache was created. No existing user profile was opened.

## Coordinator actual child result

After the author component gate, the coordinator executed the opt-in against
build/desktopipc-child.test (8,218,514 bytes), SHA256
040c25e7a9424b3146de91653310982dfe7c2c348ccc22f0ac7a68869d802d85.
The actual different-process kernel fixture passed, exit0,1.345552792s total
(the fixture itself approximately0.04s). Evidence is recorded in
reports/local/desktop-ipc-actual-kernel-child.json and .log. This is transport
identity/revocation/join evidence only; it does not claim native or collector
registration. The author did not execute that child.

## Separately approved admission mode

Four new protocol tests first failed on the missing Mode/AcceptPending/
ConnectRegistered APIs. They retain real private kernel sockets and cover no
ready response before confirmation; ACK/REG incompatibility; typed mode/operation
separation; original pending deadline and cancellation; explicit abort retaining
held leases; and confirmed handoff lifetime. The collector's separate transaction
tests first failed on missing AdmitDesktopPeer, then passed over actual private
IPC and actual RegisterDesktopPeer with controlled resource fixtures. They prove
registration precedes distinct readiness, source headless denial never acknowledges,
consent is unchanged, and canceled callers still join cleanup.

Final full tagged race passed after admission and registration-close correction:
telemetrycollector11.085s and desktopipc1.707s. The coordinator-only new-mode child
is compiled but skipped on normal tests; no new-mode different-process or native
claim follows from this gate. Old finished transport artifacts only know ACK.
Root must build a separate finished desktopipc test binary, record its hash and
select it in the collector child recipe with the additional environment variable
OTTO_COLLECTOR_PEER_REQUIRE_ADMISSION=1. Its helper requires ConnectRegistered;
the actual parent performs Service.AdmitDesktopPeer before the distinct response.

The coordinator has now executed that distinct-admission child path successfully:
collector test1.758s (fixture0.32s), selected separate artifact8,254,386 bytes,
SHA25656fa47a5e7bf8038b25a612444b12c5cb641fc6dc7e9e628c934d65b741538a7,
unchanged. reports/local/collector-actual-external-child-admission.json records
wrapper wall14.284350625s including compile. The proof includes actual collector
Register→REG, external kernel PID/cohort/RSS, distinct daemon/desktop aggregation
and cleanup join. Actual native capture, daemon mount and installed startup remain
separate; no such execution was performed by this author.
