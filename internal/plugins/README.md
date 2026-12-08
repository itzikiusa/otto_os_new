# Runtime plugins

The active source extension ABI is subprocess argv + five environment variables + loopback HTTP. It does not depend on host-language linkage. `protocol` describes it, `supervisor` owns install/lifecycle/registry and `httpapi` implements the HTTP trust boundary. The preserved Rust and Node example packages and the new standalone Go compatibility fixture use the same host protocol.

## Composition

Construct `supervisor.SQLiteRegistry` from the selected Store reader/writer, then a Manager with explicit plugin-home/data-dir/host-API URL. Construct `httpapi.NewSQLHost(store, secretStore, realAgentRunner)`. Mount `httpapi.New(Options{Manager, Tokens, Grants, Store, Host})` for paths accepted by `httpapi.Handles`; keep the daemon's Host/Origin/security middleware outside it. The handler performs bearer authentication and credential/feature authorization itself rather than trusting a permissive callback. It does not select a user profile, start a listener, start installed plugins or discover credentials during construction.

After the real listener is ready, invoke `Manager.StartEnabled`. Always call `Manager.Close` at shutdown; Go has no Rust kill-on-drop destructor. HTTP management routes require effective root and a human credential. Proxy requests require per-slug GET=view/other=edit grants; root bypasses, share/MCP restrictions remain, managed read-only writes are refused. Disabled/removed/rotated plugin tokens cannot call host API. A crashed but still enabled plugin retains its host token, matching source enabled-state authentication.

Host repo reads span registered workspaces. Jira listing excludes Linear and skips corrupt account rows; credential reads resolve the real secret reference. Host agent requests resolve an explicit provider first; defaults use the shared provider registry to skip disabled/unregistered candidates, then prefer Claude or the first enabled provider, matching source. Explicit requests may name disabled providers. Unsupported runners fail 400. Absent runtime fails 500 and never produces a canned text response. `HeadlessAgents` supplies the source Codex implementation and accepts an explicit `ClaudeRunner` PTY service; pass that real adapter to SQLHost at composition. Codex uses read-only sandbox, a unique result file, model trimming, a prompt option terminator, 600s cap, cancellation/reap, result-file cleanup and the source nonzero-with-result rule. Bounded stderr contributes at most its first 300 characters to errors.

**Claude source correction:** `plugins.rs` passes 180 seconds to `Orchestrator::run_agent` as a no-progress window. `claude_pty.rs` resets that window on progress, has a one-hour attempt backstop and retries up to three attempts. It is not a 180-second wall cap. The injected real Claude runtime must preserve these semantics. Codex has a 600-second hard cap. The SQL host must not replace the actual Claude PTY/transcript/recovery runtime with a generic print-mode subprocess. Availability of this HTTP seam alone does not prove agent-runtime migration.

## HTTP behavior

The handler owns enabled navigation, root install/list/enable/disable/remove, buffered method/query/body/identity proxying, public iframe assets, four token-authenticated host routes, slug grant administration, and capabilities (built-ins plus installed plugin slugs, including disabled installations). Audit rows are durably inserted best-effort into the selected Store. An optional observer cannot suppress that write.

Proxy caps are 16 MiB request / 64 MiB response; connect deadline 2s and complete response deadline 60s. Responses are buffered before publication, including mid-body timeout/overflow rejection. Forward only content type and authenticated identity, never the viewer bearer or spoofed caller identity headers. Return 413 for request overflow, 502 for stopped/error/response overflow and 504 for deadline. WebSocket/SSE streaming is not part of the existing source plugin proxy. Generation checks protect watcher ownership, but the source has no per-request endpoint lease or identity handshake: allocation uses a bind/read/release port and the proxy snapshots its port before request-body collection. Those residual races are not claimed closed by language-neutral compatibility.

Public asset paths `/plugins/<slug>/ui`, `.../ui/` and `.../ui/<path>` resolve only for enabled UI-bearing records. Canonical UI base stays inside plugin source and canonical asset inside UI base, including symlink containment. Serve exact extension MIME, `nosniff` and `no-referrer`. Assets can remain available while an enabled service is stopped.

Source references: `crates/otto-server/src/plugins.rs`, `feature_guard.rs:231`, `routes/grants.rs`, `crates/otto-state/src/plugins.rs`, `crates/otto-orchestrator/src/lib.rs:135`, `claude_pty.rs:160`. Source is read-only.

## Isolated verification

The coordinator runs heavy commands serially. Tests use private SQLite databases/temp plugin-home directories, real loopback HTTP and real test-binary reexec children. No installed plugin or production profile is used. Child git environments disable user/system Git configuration; inherited user daemon API tokens are cleared. The Rust acceptance initializes only a private local git repository and computes an actual deployment metric. Go fixture state survives disable/re-enable. Node runs the preserved zero-install package unchanged.

Build prerequisites from the rewrite root:

```sh
cargo build --manifest-path examples/plugins/dora-metrics/Cargo.toml --target-dir build/dora-plugin
# A release build is unnecessary for protocol acceptance.
go build -o build/go-compat-plugin ./examples/plugins/go-compat-fixture
OTTO_DORA_PLUGIN_BIN="$PWD/build/dora-plugin/debug/dora-metrics" OTTO_GO_PLUGIN_BIN="$PWD/build/go-compat-plugin" go test -race ./internal/plugins/... ./examples/plugins/go-compat-fixture
```

Tests fail explicitly when required compatibility binaries are absent; they do not silently skip language coverage. No original manifest or source package is edited to select binaries: only the isolated registry row argv is changed for acceptance.

Final coordinator verification (2026-10-23), exit 0, with both actual compatibility binaries configured:

- `go test -race ./internal/plugins/... ./examples/plugins/go-compat-fixture`: httpapi PASS 9.795s, protocol PASS 1.237s, supervisor PASS 1.313s, Go example PASS 1.267s.
- Rust DORA was built offline from the preserved destination package into `build/dora-plugin` in 4.19s, never in the source repository. The HTTP acceptance computed an actual deployment metric from a hermetic temporary git repository and checked config persistence and host repo callbacks.
- JavaScript Team Performance ran its actual preserved zero-install Node server, including config/accounts/repo HTTP routes and authenticated host callbacks.
- The actual standalone Go fixture binary exercised identity, host callbacks and private state retained across disable/re-enable. Additional real test-binary subprocesses exercised crash/reap, proxy behavior and the Codex process/result-file adapter without invoking installed Codex or Claude.
- Real private SQLite repositories verified user/plugin authentication, dynamic grants/capabilities, durable audit, revocation and Jira secret-reference resolution. Overflow/deadline/partial-response, share/managed/read-only and path/symlink containment assertions passed.

This proves the package/process/HTTP compatibility slice. Actual Claude PTY/transcript/retry service remains unavailable and is an explicit `ClaudeRunner` integration requirement; absence fails 500. Daemon lifecycle mounting, preserved plugin iframe/UI acceptance and full example business suites are separate acceptance gates. Do not mark the entire plugin feature complete from this package gate alone.

## Later source-backed integration updates

The historical2026-10-23 receipt above predates the concrete Claude adapter. The actual default application now borrows its existing Orchestrator via `NewOrchestratorClaude` (private enabled-plugin HTTP/PTY/transcript/Close PASS10.937s, default same-instance application binding PASS2.289s; `docs/parity/plugin-codecs.md`). The former final-paragraph Claude-unavailable limitation is closed at that tested boundary; whole business/browser/installed-mode acceptance remains separate.

`docs/plans/plugin-business-closure.md` records the current bounded business acceptance cohort and root-only recipes. The three new actual-language cases require explicit opt-in plus finished absolute binaries; worker pure/codec gates neither execute nor count them. `docs/parity/plugin-source-assertions.json` records all8 original cases/32 assertion sites and honestly marks candidate mappings unverified until exact predicate/replay reconciliation. The source actual proxy content-type fallback is `application/octet-stream` (`plugins.rs550–553`), matching Go; older inventory prose calling that JSON is incorrect.
