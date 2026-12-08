# Captured Rust temporary roots

Primary source: installed Rust standard library
`library/std/src/sys/paths/unix.rs` (`temp_dir`, `darwin_temp_dir`) and
`library/std/src/sys/pal/unix/conf.rs` (`confstr`), plus pinned Otto
`otto-server/src/skill_eval.rs` (`output_path`). Rust source attribution is in
`LICENSE-RUST-STD`.

`Roots.Standard` preserves Rust `env::temp_dir()` OS-path semantics.
`Roots.UTF8` preserves Eval's separate `env::var("TMPDIR")` or `/tmp` rule.

| Captured TMPDIR | Standard | UTF8 |
|---|---|---|
| Absent | Native Darwin user-temp query, `/tmp` on query failure | `/tmp` |
| Present empty | Empty relative root | Empty relative root |
| Present valid UTF-8 | Exact bytes | Exact bytes |
| Present invalid UTF-8 | Exact OS bytes | `/tmp` |

`FromCapturedTMPDIR(raw, fallback)` is pure. `CaptureFromTMPDIR(raw)` queries the
platform fallback only when raw is absent. `Capture()` captures the process
variable once. No path is trimmed, cleaned, canonicalized, or constrained.

Darwin+cgo calls actual `confstr(_CS_DARWIN_USER_TEMP_DIR)` with the source
64-byte initial hint, retries truncation, removes only the final NUL, and uses
`/tmp` on zero. A violated NUL contract panics like Rust's source assertion.
Darwin without cgo explicitly returns `ErrNativeUnavailable` for absent TMPDIR;
present values remain pure. Other Unix platforms use the source `/tmp` fallback
(Android `/data/local/tmp`). This is not a Windows temp-directory port.

Missing-API RED: `/tmp/otto-sourcetemp-api-red-corrected.log`. Staged pure no-cgo
checks passed0.220s and normal cgo race checks passed1.236s, using injected syscall
buffers only. The normal cgo suite does not call the native absent-variable path.
The first cgo overlay attempt failed because its backing filename ended in
`.pending`; the corrected `.go` backing gate is
`/tmp/otto-sourcetemp-virtual-race-corrected.log`. No source assertion was removed.

Root-only actual native query is separately guarded by tag
`otto_sourcetemp_native`, environment `OTTO_TEST_SOURCE_TEMP_NATIVE=1`, test
`TestNativeDarwinStandardTempUsesConfstr`. It launches no subprocess or file IO.
Its execution is pending; compile/pure tests do not certify native execution.


Normal physical pure race replay passed1.234s, alongside Eval8.360s in
`/tmp/otto-skilleval-captured-temp-roots-race.log`. The actual Darwin fallback
was not invoked by these worker tests.
