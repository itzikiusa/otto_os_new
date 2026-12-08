# Otto Vault plugin

The Vault [UI package](ui/README.md) carries the current Svelte page and the shared store used by Browser and IDE. The Go worker projects the full note graph from rows supplied by Otto.

## Go worker

```sh
go test ./...
go vet ./...
go build -trimpath -o dist/otto-plugin-vault ./cmd/otto-plugin-vault
```

Build with the latest Go 1.27 patch. Its Unicode 17.0 tables match the Rust 1.99.1 toolchain pinned by the source snapshot.

The first-party process protocol accepts one JSON request per line on stdin and sends a versioned response on stdout. Requests and responses are bounded to 16 MiB. A request contains ordered note, link, tag and unresolved-link rows and the existing full-graph options. The note row order determines node IDs and breaks edge budget ties.

```json
{"version":1,"input":{"notes":[{"path":"a.md","title":"A","type":"Service","reserved":false}],"edges":[],"tags":[{"path":"a.md","tag":"service"}],"ghosts":[],"options":{"mode":"full","tags":true}}}
```

The output carries Vault's existing compact graph arrays, tag offsets, flags, and truncation metadata. When capped, Go and Rust keep the same directed edge multiset. Their internal partition algorithms may return those edges in a different order.

The host uses a verified installed release when started with `OTTO_ENABLE_INSTALLED_VAULT=1` and `OTTO_FIRST_PARTY_PLUGIN_DIR` set to the install directory. Eligible full-graph cache misses send a compact columnar snapshot over the private protocol. The host owns the public contracts, authorization, file-backed store, SQLite/FTS, watches, local graph traversal and caching. Rust builds the graph whenever the worker is unavailable, busy or over the frame limit.

Sampled processing reports `plugin.vault.graph.full` with the `vault` component. The worker measurement covers projection over the decoded columns.

## Note read preview

`OTTO_ENABLE_INSTALLED_VAULT_NOTE_READ=1` lets the verified worker prepare metadata for eligible near-limit note reads. Otto checks access, opens the file, captures the text and splits the frontmatter. The worker reads that immutable snapshot, hashes its full contents and scans the Markdown body. Small notes, oversized notes, Unicode bodies and unsupported workers use the native parser. Sampled requests report `plugin.vault.note_read.prepare` through Otto Diagnostics.

The private mapped transport advertises `note_read` in its startup reply. A read frame sets bit 30 of the four-byte big-endian length and adds a four-byte big-endian body offset before the optional trace context. The reply includes the SHA-256 of the full snapshot. Scan frames keep their existing format.

## Verify against Rust

```sh
python3 verification/replay.py /path/to/frozen-otto /path/to/current/target/debug/deps --benchmark
```

The runner compiles the frozen Otto projection with the checkout's pinned Rust and existing `serde`/`serde_json` artifacts, starts both programs with sample rows and compares the outputs. It checks the cap's edge multiset independently of partition order. The optional benchmark runs 20 requests per size and measures projection separately from the transport.

Run the installed graph A/B against an isolated daemon fixture:

```sh
python3 verification/http_bench.py --daemon /path/to/ottod --installed /path/to/verified-install-root
```

The runner reopens the Rust-indexed profile with Go enabled, compares both graph scopes, and collects HTTP latency for cold, warm and indexed local reads. See the [parity inventory](verification/PARITY.md) for the rest of the Vault surface.

Add `--auth-checks` in a separate smoke run to exercise anonymous, Product grant, workspace Viewer and note-write restrictions. The Viewer request starts the worker before the timed graph samples in that mode.

The host trace probe runs the linked graph engine under an isolated parent span and verifies the installed worker's correlated duration and outcome:

```sh
python3 verification/trace_probe.py /path/to/target/debug/deps/libotto_vault-HASH.rlib /path/to/verified-install-root
```

The Quick Switcher preview uses `OTTO_ENABLE_INSTALLED_VAULT_SWITCHER=1` with the verified prepared-scorer package. It keeps a single generation-tagged snapshot and sends only the query and snapshot serial on eligible requests. Rust supplies the first ranking, handles fewer than 50,000 or more than 100,000 candidates, and serves requests whenever the matching worker snapshot is unavailable. Replay exact order, alias selection, and score bits against the frozen source:

```sh
python3 verification/switcher_replay.py /path/to/frozen-otto /path/to/current/target/debug/deps --benchmark 10000 50000
```

Run the full-daemon Switcher fixture after building the host with the preview adapter:

```sh
python3 verification/switcher_http.py --daemon /path/to/ottod --installed /path/to/verified-install-root
```
