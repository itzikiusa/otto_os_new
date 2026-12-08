# SSH planning parity

Read-only sources: `otto-ssh/src/lib.rs` config/validation/argument builders;
`otto-core/src/network_profiles.rs::valid_host`; `otto-connections/src/builders.rs`
SSH arm and keepalive options; `service.rs` optional secret lookup and key-path
selection; `keyperms.rs` advisory permission check.

`TunnelConfig` preserves host, uint16 port (JSON default 22), empty/absent user
and optional identity path. Public planners validate exactly as source open /
open_socks do. Local/SOCKS plans preserve all ordered flags: loopback binding,
BatchMode, accept-new, ExitOnForwardFailure, connect timeout, keepalive, DEBUG1,
ControlMaster=no, ControlPath=none, port, optional identity, -L/-D and -- target.
IPv6 remote hosts are bracketed while bracketed literals pass through.
Known-hosts and ssh-agent resolution remain OpenSSH defaults: no custom config,
known_hosts replacement or workspace-only file restriction is introduced.

Terminal planning preserves its distinct source behavior: absent/non-string/
empty host gives a login shell (SHELL supplied by host, else bash), host/user/
jump reject option-leading and whitespace/control values, while identity paths
pass through literally. This does not tighten terminal host validation to the
more restrictive tunnel hostname policy. Ports accept JSON unsigned integers or
Rust-compatible uint16 strings; floating/exponent numbers are rejected. Exact
CLI order, -J and terminal keepalive deference to any ssh_config mention remain.

The host injects SHELL and the user's ~/.ssh/config text through TerminalOptions;
planners never inspect actual machine configuration. The secret-reader interface
maps optional reference lookup, preserving absence and propagating storage
errors. SSH never injects a fetched password into argv or environment. Permission
and key-path helpers are pure; notably a present-but-empty direct identity path
suppresses a nested identity, matching source code despite its looser comment.
Paths outside the workspace, including absolute/home identity files, are valid.

Tests map source local/SOCKS shape, IPv6, identity omission, default port,
host/user validation, terminal full/minimal/missing-host, unsafe options,
ssh_config overrides, key mode warnings and readiness-line cases. Fixtures also
cover malformed JSON config, integer boundaries, direct/nested identity
precedence and optional secret-read/error propagation. No process, network,
real Keychain or real key-file access occurs. Coordinator observed expected red
undefined API errors before production files were written; coordinator subsequently ran the complete package under the race detector: PASS, 1.360 s. No Go commands were run by this worker.

This package is planning only: child spawn/lifecycle, readiness stderr drains,
port reservation/retry, diagnosis, remote commands/DB builders, authorization,
SFTP and actual file/secret-store adapters remain separate runtime work.
