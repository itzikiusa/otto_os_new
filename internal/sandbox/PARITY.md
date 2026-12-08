# Sandbox source mapping

Source: `crates/otto-sandbox/src/lib.rs` (1,763 lines), its 25 unit tests,
`tests/seatbelt_exec.rs` (16 macOS execution tests), and the source session
manager's `sandbox_decision`, `sandbox_policy`, `apply_sandbox` and
`process_sandbox_policy` helpers. The source reference is read-only.

`policy.go`, `lists.go` and `cache.go` port every public sandbox function:
ForAgent, ForTool, DenyProjectAgentConfig, HardenReadOnly, AllowProviderHome,
ToSBPL, Wrap, AgentCacheEnv, SeedAgentCache, UnsafeSessionCWD and IsSupported.
Decision additionally exposes the source manager's pure settings classifier.
Policy lists preserve source order; Seatbelt trailing rule order is observable.

Ordinary reads remain global. Writes are confined to the source grants;
unrelated outside-workspace reads are intentionally supported. Worktree git
common directories are supplied as explicit extras by the manager; this package
does not run Git. CLI state directories and direct-child state files are granted,
with scripts, instructions, hooks, MCP configuration and extension points denied.
The data directory's work areas and own provider account are reopened after its
deny, while state/secret files, other accounts and desktop WebKit storage stay
hidden. Design working copies precede the explicit blob-store deny. Existing Git
configuration/hook/admin-pointer denies follow all work-area grants.

ForTool preserves source blanket Mach lookup and no network. Agent Mach lookup
uses the source allowlist; launchctl execution stays denied. Network None,
LoopbackOnly and Full generate the source rules without inventing an outbound
SSRF policy. Read-only hardening protects project instructions, per-project
memory and credential stores while preserving source workspace writes.

Sandboxing remains opt-in for ordinary agent sessions, unavailable-host and
connection-session no-ops remain manager responsibilities, and read-only sessions
force Full-network confinement when the host supports Seatbelt. Unknown custom
providers are confined when enabled unless explicitly exempted; omission from
the legacy builtin provider list exempts only known builtin providers.

Private caches link existing Cargo/Gradle config and credentials without copying
secret bytes or replacing targets. Seed failures are best-effort like source.
Path canonicalization resolves existing ancestors. SBPL paths use Rust lossy UTF8
sequence boundaries; paths unsuitable for regex literals receive no regex grant.

## Verification and limitations

`policy_test.go` groups all source unit-test concerns: SBPL baseline/roots/network/
wrap, data/design/accounts, Mach escape routes, home and CLI state restrictions,
git/worktree order and de-duplication, canonicalization and unsafe cwd, read-only
and provider shadow homes, tool settings, private cache symlinks, decision defaults
and legacy exemptions. Malformed UTF8 paths have a separate pure regression.
Only synthetic private filesystem fixtures are read or written.

Initial missing Policy/ForAgent/NetworkPolicy RED preceded production. The UTF8
regression then observed one replacement character versus source two for adjacent
invalid bytes, before the Rust-compatible conversion fix. Full bounded race gate:
`GOMAXPROCS=2 dev/go test -race -p 2 -tags sqlite_fts5 ./internal/sandbox
./internal/sessionnetwork -count=1`: sandbox 1.262 seconds, sessionnetwork 1.812
seconds, exit 0. These are pure policy/private-store gates; no sandbox-exec, SSH,
credential provider or user CLI was executed.

Subsequent cache-environment UTF8 regression observed raw invalid bytes before
the same source lossy-display conversion was applied. Its first rerun exposed a
test assertion using rune membership for an invalid byte; the assertion now
checks byte substrings, retaining the source replacement-boundary expectation.

The 16 source macOS execution tests remain an explicit native acceptance gate:
write/read/exec separation; commits; data and design isolation; Git hooks/config;
home code-loading configuration; symlinked Claude home; provider accounts;
read-only project configuration; worktree gitdir; context bundles; CLI-state
allowlists; private shared-cache isolation; home/LaunchAgents; credential and
instruction denial; Codex shadow home. Pure generated-rule evidence does not
claim those OS enforcement checks passed. Three grouped synthetic execution
fixtures are staged in seatbelt_integration_test.go behind the explicit Darwin
seatbelt_integration build tag. They cover baseline outside reads/write isolation,
data/design/accounts/Git metadata and CLI/symlink/readonly/shadow-home enforcement.
They do not execute a real Git commit or LaunchServices probe. Coordinator-only
command: `GOMAXPROCS=2 dev/go test -p 2 -tags seatbelt_integration
./internal/sandbox -run TestNativeSeatbelt -count=1`. Actual manager wrapping and
configured data/home/provider-root inputs require its integration gate.

Coordinator subsequently ran those three actual native Seatbelt fixture groups:
exit 0 in 1.131 seconds, log `reports/local/native-seatbelt-integration.log`.
This verifies the grouped OS checks above, without implying every original Git
commit or LaunchServices probe was executed. A later source review also exposed
and fixed missing-leaf symlink/.., unresolved component-prefix/tail and relative
fallback semantics; each had observed semantic RED, followed by full pure sandbox
race GREEN in 1.250 seconds.
