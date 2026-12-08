# Existing-path identity and source file synchronization

`Canonical(path)` extracts Vault's existing platform implementation for shared
use by Design Hall. Darwin with CGO uses libc `realpath(path, NULL)`, including
its actual APFS spelling and errno behavior. Canonical identity joins symlink
and spelling aliases, while retaining distinct hardlink path names. It does
not return inode identity or guard subsequent filesystem operations against
concurrent path replacement.

The unchanged `!darwin || !cgo` fallback uses `filepath.EvalSymlinks` followed
by `filepath.Abs`. Darwin without CGO retains that fallback's existing limits;
case-insensitive APFS alias parity is not claimed for that build.

`SyncAll(fd)` leaves descriptor ownership with its caller. Darwin uses
`F_FULLFSYNC`, retries `EINTR`, and returns other errors without an `fsync`
fallback, matching Rust `File::sync_all` and the previous Vault implementation.
Linux retains the previous retrying `fsync` implementation. The Darwin-only
`FullSync` callback is the existing syscall test seam, exported narrowly so
Vault's original injected assertions continue to exercise the shared loop.
Production callers use `SyncAll`.

Source consumers are `otto-vault/src/engine.rs` canonical path checks and
`otto-design/src/blobs.rs` root identity and `write_synced`/directory sync.
Vault's existing canonical and synchronization wrappers and tests are retained.
Recovery's deliberately plain `fsync` remains separate and unchanged.

Tests first reproduced missing `Canonical`, `SyncAll`, and `FullSync` APIs.
The private CGO-disabled leaf gate passed in 0.214s; it executed temporary
path/symlink/hardlink checks and injected synchronization calls, not actual
`F_FULLFSYNC`. Actual Darwin CGO case-alias/errno and owned-file synchronization
tests remain coordinator-owned gates. No power-loss durability claim follows
from these tests.
