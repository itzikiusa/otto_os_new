# Session network profiles

Source: `otto-core/src/network_profiles.rs` (164 lines),
`otto-state/src/network_profiles.rs` (136), and
`otto-sessions/src/network.rs` (538). This package implements their types,
validation, saved-profile repository, launch authorization and tunnel lifecycle.
Network-profile HTTP routing is a separate server boundary and is not mounted
by this package. Existing migration 0137 is reused unchanged.

`ProfileInput`, `Profile`, `Endpoint`, `LocalEndpoint` and `Status` preserve source
JSON names, optional nulls, flattened profile input and chrono timestamps.
Validation keeps the source byte limits, case-insensitive endpoint uniqueness,
DNS/bracketed-IPv6 host rules and explicit *_HOST/*_PORT/PGHOST/PGPORT mappings.
Unbracketed IPv6 and reserved environment prefixes remain rejected. Known fields
use shared Serde parsing for required/default/null/type/duplicate/Unicode rules.

`NewRepo(store)` exposes every source repository method: Get, List, Create,
Update and Selected. List orders by name,id; names are trimmed on writes;
updates use version compare-and-swap; no delete API is fabricated. Selection
distinguishes absent/null from invalid IDs, rejects cross-workspace and archived
profiles, and validates persisted endpoints again. Connection kind/workspace
validation and all source error messages are retained. Corrupt JSON/timestamps
fail the query rather than silently disappearing from lists.

`New(store, Options{Opener, PollInterval})` uses the real existing SSH runtime by
default; Opener injection is for explicit process/test adapters. Prepare returns
nil without a selected profile. Selected profiles reload their creating user and
recheck disabled state, workspace membership, current connection visibility,
Connections Edit for legacy ACLs or View for enforced ACLs, then actual shell
resource permission. Root is the source user-root axis. No tokens or stored
passwords are fetched: SSH relies on its normal identity/config inputs.

SSHConfig preserves source empty/null/string/numeric port behavior, nonzero-u16
validation, narrower ASCII username validation and explicit rejection of a saved
jump parameter (ProxyJump belongs in SSH config). The source endpoint destination
is intentionally not passed through outbound netguard: internal database/service
targets are this feature's purpose. Existing sshruntime handles loopback binding,
readiness proof, retries, stderr, kill/reap and key/config command arguments.

PrepareProfile creates forwards in endpoint order, preserving environment pair
order and duplicates implied by the source. OTTO_TUNNEL_<NAME>_HOST/PORT and
explicit mapping names reference 127.0.0.1 and the actual allocated local port;
OTTO_NETWORK_ENDPOINTS contains only non-secret endpoint metadata. Partial
failure closes all prior forwards. Go callers must Close an unconsumed Prepared
explicitly (Rust uses Drop); Activate consumes its tunnel ownership.

Activate(id, prepared, exited) replaces the previous generation. The exit channel
must close at child exit, independently of output drain. A source-default one
second monitor detects dead tunnels, preserves stderr or the source reconnect
diagnostic, closes every forward and retains error status. Child exit produces
stopped status; Clear erases retained status to disabled. Old monitors never
clear a replacement. Close cancels and joins monitors and owned tunnels before
the borrowing Store is closed. Status snapshots do not expose mutable internals.

## Test mapping and evidence

The two source core tests map to
TestProfileValidationExactMappingsAndHostRules (plus stricter Serde/null cases).
The four source network tests map to authorization rechecks, exact environment
and partial cleanup, PTY-exit stopped status, and replacement/death preservation
tests in network_test.go. Added temporary-store tests cover every repository
method, stale CAS, archived/cross-workspace selection, corrupt rows, exact SSH
config defaults and complete Prepare composition. Fresh connection insertion's
empty enforced ACL is deliberately asserted to deny shell until initialized.

Expected missing-model/repo/runtime compile RED preceded implementation. Full
bounded owned-wrapper race passed: sandbox 1.262 seconds and sessionnetwork 1.812
seconds. Additional unchanged-production branch/roundtrip/snapshot/shutdown tests
passed the sessionnetwork race gate in 2.059 seconds. Tests inject synthetic
tunnel handles; they do not run SSH, access real
credentials, inspect real network profiles or connect to remote services. Actual
SSH/provider/process acceptance and SessionManager prepare/activate/retire wiring
remain coordinator-owned gates; no callable terminal/agent feature is implied by
this dependency package alone.
