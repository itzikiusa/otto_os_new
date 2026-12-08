# Installed supervisor checkpoint

Source authority: frozen1f `apps/desktop/src-tauri/src/supervisor.rs`; file hash and lexical inventory are in `source-inventory.json` (5 original tests/21 assertion macros). Counts alone are not successor reconciliation or execution. This package is not mounted into the desktop, and its existence does not certify end-user release/profile adoption, Keychain identity, signing, installed launchd, or the remaining native commands.

Real production components are present: fixed-authority Darwin `/bin/launchctl` runner with no shell, shared2s source health/meta client, exact four typed bridge methods and status/publication/recovery table, captured explicit paths/UID/label, copy/hash/receipt/generation deployment, canonical daemon/helper/UI environment and journaled restoration. Private tests inject launchctl command results; they use real temporary filesystem generations and real private HTTP, not a real launchd job or application. Default construction executes no command/request and chooses no default profile. The optional shared processidentity observation never grants PID/name signal authority.

The source one-binary replacement protocol is explicitly extended for the rewrite's required finished helper and UI: full immutable generations, stable current/previous references, captured canonical generation, source30s launchd timeout/Interactive mode, source secret selection, journaled plist/current multi-step transition and rollback. Plist and current updates are separate atomic inode operations, not a power-loss-atomic transaction. Old generations are retained. Unexpected recorded-state edits must refuse automatic recovery, preserving diagnostic journal and unrelated state. No release certification is inferred from local file hashes/receipt.

Known observed sequence: missing-API RED before production; actual semantic RED for failed first-bootstrap alias residue and a healthy Start bypassing a pending journal; both were repaired and the coordinator's7-test focused race recheck passed1.992s (`reports/local/desktop-supervisor-fix-check.log`). The expanded actual race run then failed only `TestJournalRecoveryRefusesDamagedPriorGeneration` (`reports/local/desktop-supervisor-expanded.log`, package2.807s): rollback selected a prior daemon despite a corrupted prior helper. Recovery now revalidates the complete captured prior receipt/file set before changing any link, plist or launchd state. Failure leaves the active selection and journal intact. All existing regression assertions remain unchanged. The subsequent scoped private command `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/desktop/supervisor -count=1` passed (exit0, package3.712s;17 top-level tests and10 subtests).

The private gate covers crash-boundary/rollback/command-concurrency/cancellation cases; independent source review remains outstanding. Root alone later owns disposable-job Darwin execution and app integration; native behavior, real job persistence across shell exit, loaded PID incarnation evidence and actual helper/UI use are not established by injected command traces. Current source-profile defaults/real job/Keychain/signing/publication remain untouched.

Integration must pass one explicit complete verified artifact set, owned lifecycle context, absolute paths, per-user UID/label, actual loopback origin/version and actual bridge event publisher to `New`; keep the resulting service as the `bridge.DaemonService` and call `EnsureAndPublish` from the installed startup path. Close and join it before releasing its event/native host dependencies; Close deliberately leaves the installed daemon running. This leaf neither changes the development entrypoint's required data directory nor adopts an existing installation. Remaining packaging work includes the installed no-argument entrypoint/profile-adoption contract, finished-helper provenance/release qualification, complete native app assets/Info.plist/bundle identifiers, real disposable launchd and canonical helper/UI verification, signing/entitlements/TCC/Keychain compatibility, release assembly verification and full measured build/non-E2E/E2E acceptance. No app bundle or end-user release is certified here.

2026-10-24 additive native composition seam: `AssociateBundle` captures the actual
source-style sibling ottod against the selected full hashed artifact set, with
no PATH/profile discovery; `NewHost` supplies the exact4 typed commands and binds
the actual native EventRouter after native host construction. Before binding it
is explicitly unavailable, rather than pretending publication. Constructor has
no install/launch/HTTP effects. New private actual-bridge dispatch/association/
publication/close fixtures ran missing-API RED first, then normal combined race
GREEN supervisor3.965s/bridge1.147s. An additional source alias RED corrected an
accidental read/nofollow requirement on the captured desktop executable. Existing
lifecycle/journal assertions are preserved. Root app/main wiring and any actual
launchd/AppKit/finished-helper execution remain pending, separately authorized.
See docs/parity/native-installed-supervisor-composition.md for root ownership,
exact API/lifetime recipe and unperformed actual opt-in evidence requirements.

2026-10-24 opt-in installed peer deployment: `Options.Peer` / `HostOptions.Peer`
carry copied `PeerDeployment` values (finished desktop path/SHA, deployed daemon
path/SHA, absolute socket, explicit Wails-origin opt-in). A nil peer keeps the
previous artifact-only schema1 identity and plist. An opted-in schema2 receipt
hashes the artifact records and schema1 peer descriptor together. Consequently
an outer-native-app-only update changes the generation even when the daemon,
SQL helper and UI bytes are unchanged. The selected daemon path is the captured
raw `DataDir/bin/current/ottod`, not the bundled source path; the actual kernel
peer layer resolves and pins its file identity rather than comparing raw strings.

`desktop-peer.json` is atomically staged with mode0600 in the immutable profile
bin generation. The plist contains exactly `OTTO_DESKTOP_PEER_DESCRIPTOR` pointing
at that canonical generation file. There is no separately mutable peer journal:
existing current/plist transaction recovery restores the full old descriptor and
artifact set together. Old generations remain retained. Opted-in reconciliation
also compares the desired plist; a healthy identical generation/plist retains
source unchanged-ensure behavior. Desktop bytes are reverified before staging.

The shared `ReadPeerDeployment(path, ownerUID)` decoder checks a nofollow regular
owner-private descriptor, matching embedded UID, strict required/unknown/duplicate
JSON fields, complete generation receipt/files and both actual selected executable
hashes. It retains OS resolution of captured symlink/.. spellings, including the
raw socket. It issues no process identity, native receipt, readiness or telemetry
mode grant. Root must still choose the actual native-pending service and use the
kernel-authenticated REG handshake. File hashes do not attest signing or mapped
executable pages. The descriptor's bounded64KiB file frame is this new private
protocol's format, not a limit on user workspace paths or source operations.

`Host.PeerDeployment` / `GenerationID` return immutable selectors paired to that
Host. `SubscribePeerChanges` atomically queues an initial snapshot and coalesces
monotonic epochs after source ensure/start/restart/install settles, including a
failed command. Unadmitted commands emit nothing. Unsubscribe and Host.Close
synchronously retire channels, with no timers or observer goroutines. An epoch
never means readiness; native consumers must revoke/join old clients and complete
actual registration. The original four command names and persistent-daemon-on-shell-
close ownership remain unchanged.

Missing-API RED preceded implementation; additional semantic RED caught desktop
replacement between capture and installation, repaired by pre-stage verification.
Eight retained private tests cover identity/stability, descriptor/plist validation,
rollback, changed desktop, command epochs, raw aliases, strict fields and immutable
Host selectors. Full private supervisor/bridge race gate passed6.195s/1.267s before
normal-graph promotion; subsequent normal gate is reported to the coordinator.
These recording-command/private-file checks are not installed launchd, signing,
actual Wails-client readiness or release certification. Entrypoint staging remains
off graph and root owns daemon/native composition and actual execution.
