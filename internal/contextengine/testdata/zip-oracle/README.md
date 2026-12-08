# Pinned source ZIP oracle

This leaf program pins the same zip9.0.4 (`default-features=false`, `deflate`) and serde_json1.0.151 as the source, with typed-path0.12.3 constrained to the source Cargo.lock. It reads JSONL synthetic archive bytes from stdin and emits archive acceptance, each original/enclosed name, directory detection and body-read result. It does not read profiles or write extracted files.

`fixtures.jsonl` is generated deterministically by the adjacent Python standard-library script. Cases cover raw ZIP, arbitrary leading/trailing bytes, a valid ZIP embedded in multipart framing, multipart without ZIP, normalized parent components, traversal underflow, Windows separators/drive and leading root.

The coordinator must compile/run the oracle with explicitly owned Cargo target/cache paths and its build coordination. No Rust compiler was run by this worker. After compilation, feed `fixtures.jsonl` to the executable and preserve its JSONL output as evidence; do not infer that a successful archive parse means every enclosed name is safe (the underflow case parses an archive but yields no enclosed name for the unsafe entry).

Source proof behind the corrected new-port assertions:

- `zip9.0.4/src/read/zip_archive.rs:362`: `new` uses default Config.
- `src/read/config.rs`: default ArchiveOffset is Detect.
- `src/format/find_central_directory.rs`: scans for shifted central directory and permits trailing bytes, explicitly relaxed for garbage after the comment.
- `src/path.rs:57`: Windows-component normalization, leading prefix/root handling, parent underflow refusal, and verbatim slash checks.
- `src/format/functions.rs:10`: directory names end in slash or backslash.

These corrections replace assumptions in new Go port fixtures. Original frozen source/UI assertions are unchanged.


Cost/coordination plan: reuse the coordinator-owned registry/cache and take the single Rust slot only after the current SQL build finishes. This is a leaf program with ZIP/JSON dependencies and pure-Rust deflate backends (zlib-rs/Zopfli), not the source app/SQLite dependency graph. The nine JSONL inputs total3567 bytes; oracle output contains only these synthetic entry names/bytes. Compilation time, peak disk and memory are unmeasured until that authorized run; do not start a concurrent Cargo build or delete another target tree. Preserve its generated Cargo.lock and output when run.
