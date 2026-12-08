# Local editor language servers

This package handles semantic hover, definition and completion for local Go and C/C++ projects, including edits to an unsaved buffer. `StartGo` and `StartCpp` launch the selected `gopls` or `clangd` directly, speak Content-Length framed LSP and return the original JSON result. The methods accept zero-based UTF-16 positions and absolute document paths.

The compatibility host owns `/ws/lsp`, authentication, workspace/project scope, toolchain resolution, environment filtering and process authorization. It can construct `GoLease` or `LocalLease` after those checks, using its opened project root, resolved module root, absolute server executable, effective environment and Go build tags when applicable. Keep one session tied to the authorizing owner and runtime lease. Correlate each raw result with the existing editor JSON-RPC response ID and pass notifications through the host's existing document rules. The adapter can reuse these methods for a migrated query cohort while retaining the native service for other editor capabilities. Cancel a query with its request context. Close the session on lease revocation or shutdown to reap the child.

The worker repeats the project containment check for the module root and every document. New unsaved files use their canonical nearest existing ancestor. Clangd follows the frozen compilation database search order within the authorized project. The session accepts only the three read-only query methods, declines server-initiated workspace edits, and starts with the supplied authorized environment. Unix process groups are terminated and reaped. The raw server capabilities are available for host reconciliation, and the adapter must advertise only the calls it can serve.

Source is Otto Rust `371648f89e213d9667ba26be26a30b00f07b5054`. Language IDs come from `crates/otto-ide/src/types.rs`. Server argv, Go build tags and workspace settings, and memory and compilation database defaults come from `lsp_host/servers.rs`, `go_build_tags.rs`, `lsp_host/pool_spawn.rs`, `lsp_host/ws_bridge.rs` and `lsp_host/pool_mux_rpc.rs`. The framing implementation and its original tests come from the Otto Go checkout at `6ebb7b5ec09c367888fd0570547d8cf74861f889`.

The [gopls receipt](testdata/gopls-editor-results.ndjson) and [clangd receipt](testdata/clangd-editor-results.ndjson) contain real replies from gopls v0.24.0 and Apple clangd 21.0.0. Each fixture exercises a source-level build condition enabled by the current project settings, UTF-16 positions after a non-BMP character, and completion after an unsaved `didChange`. Fixture root paths were normalized to `/fixture-root`. Separate tests cover configuration requests, cancellation ID delivery, a late reply followed by another query, out-of-project and symlink paths, and child reaping. The Go fixture uses temporary caches and module storage and disables dependency downloads.

```sh
OTTO_IDE_TEST_GOPLS=/absolute/path/to/gopls \
OTTO_IDE_TEST_CLANGD=/absolute/path/to/clangd \
GOTOOLCHAIN=go1.27.4 GOPROXY=off go test -race ./internal/locallsp
```

## Existing WebSocket mux

The launch plans are executable using `otto-plugin-ide --local-editor-lsp <language> <project-root> <module-root> <resolved-executable>`. The compatibility host can probe `--local-editor-lsp-profile <language>` for `1`. The existing `--local-editor-lsp-protocol` probe covers the original Go and C/C++ profiles. The host attaches its existing Content-Length stream and sends its normal LSP initialize/settings messages. On Unix the worker replaces its process with the local language server and preserves its PID, group and stdio. There is no extra startup frame. The ordinary IDE Markdown worker protocol remains available without arguments. Launch and transport telemetry for the raw LSP path belongs to the supervising host so the LSP stream remains unchanged.

The worker accepts the frozen local resolver's built-in launch combinations.

| Language | Server | Launch behavior |
| --- | --- | --- |
| `go` | `gopls` | Go memory defaults |
| `cpp` | `clangd` | Built-in arguments and authorized compilation database |
| `typescript`, `javascript` | `typescript-language-server`, `vtsls` | `--stdio` and the Node heap default |
| `python` | `pyright-langserver`, `basedpyright-langserver`, `pylsp` | Pyright runs with `--stdio` and the Node heap default. Pylsp uses its default stdio launch. |
| `rust` | `rust-analyzer` | Default `RA_LRU_CAP=128` |
| `java` | `jdtls` | Built-in JVM flags, the host's cache directory, and an optional host-selected Lombok agent |

The Java launch receives an existing absolute cache directory in `OTTO_IDE_JDTLS_CACHE` and an optional absolute jar path in `OTTO_IDE_JDTLS_LOMBOK`. The worker consumes these before launching the server. Project-specific workspace settings and refresh capabilities travel through the host's existing initialize and configuration messages.

`TestBuiltinProfileWire` uses the installed servers to exercise diagnostic publication and clearing after an unsaved edit. The JS/TS fixtures verify inlay hints, CodeLens refresh and resolved reference locations. The Python fixture verifies call hierarchy. The Java fixture verifies call hierarchy and reference CodeLens over an isolated Eclipse project. `TestRustProfileRetainsArchivedRefreshAndReferenceMessages` uses a controlled peer to verify `rust-analyzer.showReferences`, the refresh request and acknowledgment, and the default environment. The real Rust semantic server requires an installed `rust-analyzer` component.

```sh
OTTO_IDE_TEST_TYPESCRIPT=/absolute/path/to/typescript-language-server \
OTTO_IDE_TEST_PYRIGHT=/absolute/path/to/pyright-langserver \
OTTO_IDE_TEST_JDTLS=/absolute/path/to/jdtls \
GOTOOLCHAIN=go1.27.4 GOPROXY=off go test -race ./cmd/otto-plugin-ide -run 'TestBuiltinProfileWire|TestRustProfileRetainsArchivedRefreshAndReferenceMessages'
```
