# Settings repository parity

Source: `crates/otto-state/src/settings.rs`; implementation `settings.go`.
All public methods are ported: New, Get, GetCached, Put, PutMany, Delete, All.
Settings remain dynamic JSON KV rows. Raw JSON results distinguish missing keys
(nil) from stored null, retain numeric precision, and copy cache values so a
caller's edits cannot mutate another read. Put upserts, Delete tolerates absent
keys, All strictly validates every row.

The process-wide mutex cache is keyed by shared Store identity and key, so
repository objects using the same pool invalidate each other while independent
databases remain isolated. TTL uses monotonic elapsed time; zero TTL always
reads through. Both present and missing values are cached. Source's bound is
retained: clear the entire cache when its length is greater than 256 before
inserting a refreshed entry. Cache keys retain a bounded Store pointer rather
than Rust's numeric pool ID, avoiding unsafe pointer reuse.

Put/Delete invalidate before and after every write; PutMany invalidates all keys
before and after its one transaction, including failure. Batches process keys in
sorted order as serde_json's default map does. Later errors roll back earlier
keys. Query/error operation labels match source, with shared core domain error
variants; underlying driver/parser diagnostic text differs.

All four source constants and two pure setting policies are preserved. Otto MCP
is enabled by default; a scalar bool overrides globally and a workspace-object
bool overrides for that workspace. Missing, null or malformed shapes default ON.
PR drafting trims an explicit nonblank model; all other shapes use haiku.

Tests map source batch/cache-refresh, cache repeats/direct-write staleness/
in-process invalidation/deletion/zero TTL, MCP precedence, and drafting model
fallback. Added fixtures cover independent pools, detached cache values,
concurrent reads/writes, atomic batch failure, precise JSON/null values, missing
keys and malformed row/error contexts. Source's migration-0183 sandbox exemption
case is migration-owned; this package does not re-run or alter migrations.
All tests use temporary isolated SQLite, never a real profile database.
Coordinator observed undefined repository APIs RED before implementation.
Coordinator observed the full package passing without the race detector in 1.906 s. Coordinator subsequently observed complete race-detector PASS in 2.872 s.
