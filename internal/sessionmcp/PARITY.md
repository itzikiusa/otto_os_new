# Session MCP launch leaf

This package ports reference `crates/otto-sessions/src/mcp.rs`,
`manager/mcp_sync.rs`, `manager/otto_tools_env.rs`, and the manager's
`maybe_enable_otto_tools` / `revoke_session_credentials` paths. It does not
execute a server, implement the outward tool catalog, or activate native agent
MCP support by itself. Actual MCP tools dispatch/HTTP and the control plane
remain separately owned dependencies.

## Integration contract

`New(ctx, Options)` borrows the actual sessions repository, optional `auth.Repo`,
settings `Get`, and fallible `ServerSource.EnabledServers(ctx, workspaceID)`.
The provider must return the workspace's enabled servers, with real secret
overlays and failures preserved. No provider means known empty. An error means
unknown, preserving existing managed user entries and private launcher env files.

The manager holds `ActivationGate().Read(ctx)` from create/restart entry through
publication or failure. `Prepare(ctx, row, liveIDs)` deliberately never nests a
read lease. It returns per-process `Injection{Args, Env}`; credentials in Env
must never enter metadata or command logs. The manager applies this before
context/ingest/account/network/sandbox launch preparation at the source call
sites. Native named-account homes remain managed by the actual manager; this
leaf writes project launchers under Session.CWD and private files under its
configured TempDir, and never sets HOME/CODEX_HOME/CLAUDE_CONFIG_DIR.

The manager calls `Cleanup(ctx, owner, sessionID)` after failed spawn and on
exit/kill/suspend/archive/remove. Held detach preserves credentials. Cleanup
removes Codex files, revokes durable session ownership using `auth.Repo`, then
falls back to its volatile row-ID index. A durable revocation failure preserves
the index and prevents replacement minting. There is no parallel token store.
Ordinary tokens use the source managed API authority; vault-docs-review uses
the actual narrowed, internal reviewer credential. Profiles preserve order and
duplicates after the source string/trim/comma filtering.

`Service.Close()` refuses new work, cancels and joins admitted work before the
borrowed store closes, and preserves credentials held across a daemon handoff.
Shutdown order is manager observers/activity/credential retirement first, leaf
Close second, borrowed state last. Context-aware provider callbacks must finish
when canceled; Go cannot interrupt a callback ignoring its context.

Control-plane disable/remove holds the same gate's write lease through
`Launchers().RetireUserServer(ctx,cwd,name,apply)`, credential retirement and
policy commit. Preview never writes. All three launchers are ownership-checked
before any mutation. Untracked direct entries refuse enforcement. Filesystem
write failure can still produce the source partial-write result after successful
preflight; this is not advertised as a multi-file filesystem transaction.
`SweepLauncherEnvFiles(ctx,name)` removes only the exact Rust-hashed suffix,
across cwd copies. Reconciliation/retirement share one process-global raw-cwd
lock. Only browser sharing canonicalizes cwd aliases.

## Source behavior deliberately preserved

- JSON `.mcp.json` is reconciled for every provider; agy additionally uses
  `.agents/mcp_config.json`, Grok `.grok/config.toml`, Codex per-spawn overrides.
- Reserved `otto` and `otto-browser` names cannot become user-server entries.
  JSON marker absence adopts reserved/currently-enabled names only; disabled,
  unmarked legacy names remain indistinguishable from hand edits.
- Grok edits use the TOML 1.1 parser's expression spans and copy unrelated bytes,
  comments, quote choices and inline-table layout. No whole-document map rewrite.
  Root inline `mcp_servers` is refused by normal reconciliation, matching
  `toml_edit::Item::as_table_mut`; retirement's `as_table` ignores it.
- Shared launchers never persist per-session env. User env resides in private
  0600 files and is loaded by the exact source POSIX shell script. Invalid shell
  keys skip delivery. Codex sanitizes names and gives original bare keys priority.
- Browser discovery uses explicit shell-split env, binary sibling, existing PATH,
  then the source pinned `@playwright/mcp@0.0.82` fallback. No executable check
  is added to the source `is_file` check. This package does not download it.
- First-party/user timeout overrides remain 960/600 seconds.
- Settings plumbing absent or auth absent means first-party off. With settings
  present, missing/error/nonboolean values use the source default-on predicate;
  a failed lookup discards even a partially returned value.
- Browser shared-file union includes live browser sessions at canonical cwd;
  Codex browser flags depend only on the current session's own bool opt-in.
- Provider snapshots clear stale error/skip fields with JSON merge-patch null.
  Unknown users remain unclaimed for Grok/Codex. Successful Grok reconciliation
  retains the source quirk: its marker/snapshot lists desired names even if a
  particular invalid-env server was omitted. Failed first-party Grok writing
  still reports the minted first-party entry; failed Codex creds writing keeps
  inherited env but omits first-party Codex delivery. These are not tightened.
- Git exclusions append only the three anchored artifacts to local common-dir
  `info/exclude`, including linked worktrees/nested cwd; no tracked ignore edits
  or git subprocess. Invalid UTF-8/read failures preserve user files.
- Go's removal wrapper matches Rust `remove_file`: directories, even empty,
  are never removed as credential files.

## Source test mapping

Reference `mcp.rs` currently contains 22 `#[test]` cases (not 25). Behavioral
coverage is consolidated rather than mechanically preserving Rust test names.

| Reference case(s) | Go behavioral test(s) |
| --- | --- |
| reconcile_writes_managed_set_and_marker; disable_propagates_removal; empty_set_removes_managed_preserves_hand_added | TestJSONManagedSetDisableAndUntrackedEntries |
| missing_marker_adopts_reserved_and_matching_names; user_server_with_reserved_name_is_skipped | TestMissingMarkerAdoptsOnlyReservedAndCurrentlyEnabledNames |
| concurrent_reconciles_do_not_lose_updates | TestLauncherConcurrentReconciliationIsAtomic |
| agy_config_reconciles_into_agents_dir | TestAGYHasOwnLauncherAndSecretEnvIsOutsideCWD |
| grok_project_config_upsert_preserves_user_entries; grok_project_config_created_when_missing; grok_user_servers_reconcile_and_remove | TestGrokLosslessManagedTablesAndTOML11; TestGrokUnmarkedEntriesAndFailedEnvMarkerSourceQuirk |
| secret_env_never_lands_under_the_cwd_and_launchers_are_git_excluded; agy_launcher_is_git_excluded_once_in_repos_and_worktrees | TestAllLauncherFormatsKeepResolvedSecretsOutsideCWD; TestLauncherGitExcludesNestedAndLinkedWorktree |
| codex_mcp_inject_args_builds_c_overrides; codex_mcp_inject_args_escapes_quotes_and_backslashes; codex_user_server_args_builds_and_skips; codex_user_server_env_stays_off_argv | TestCodexExactOverridesAndNoCredentialsOnArgv; TestServiceReviewerNarrowScopeCodexCredsAndPrivateUserEnv |
| codex_browser_args_attach_otto_browser | TestServiceReviewerNarrowScopeCodexCredsAndPrivateUserEnv; TestServiceBrowserUnionOnlyAffectsSharedFilesNotCodexFlags |
| unknown_user_set_preserves_managed_user_entries | TestUnknownServerLookupPreservesManagedUsersButReconcilesReserved; TestServiceLookupFaultPreservesManagedUsersAndClearsStaleMetaOnRecovery |
| unreadable_launcher_is_not_overwritten | TestUnreadableOrNonUTF8LauncherIsNeverOverwritten |
| retiring_direct_credentials_preserves_other_servers_and_preview_is_readonly; retiring_refuses_untracked_agy_entry | TestRetirePreviewsAndChecksEveryLauncherBeforeWriting; TestRetirementRefusesUntrackedAGYBeforeAnyJSONMutation; TestRetirePreservesNonStringMarkerItems |
| reconcile_and_sweep_remove_stale_launcher_env_files | TestSweepLauncherEnvFilesUsesExactNameSuffix; TestNoOpDoesNotCreateLaunchersAndUnknownEnvIsPreserved |

Additional tests cover actual durable auth authority, reviewer scope, private
Codex credentials, retirement without an in-memory index, held handoff, failed
revocation, scope/profile identity, partial settings errors, empty env keys,
source provider snapshot quirks, lossless/non-array TOML marker replacements,
arbitrary quoted server names, UTF-8 failures, fair/cancellable activation waits,
service cancellation and joins. All tests use private SQLite/filesystem/local
POSIX shell fixtures. No SSH, real profile or native agent connectivity is claimed.

`internal/rusthash` verifies launcher identity encoding against seven actual Rust
DefaultHasher string vectors and eight exact K8s source vectors, generated by
`testdata/rust-default-hasher/oracle.rs` using rustc 1.99.0 on a 64-bit target.
The parser dependency is pinned by the coordinator to go-toml/v2 v2.4.3, the
stable TOML 1.1 release verified against the official module registry/tagged docs.

## Observed verification

Tests were written before production APIs. Foundation and service phases each
first failed on missing APIs. Adversarial tests then produced semantic failures
for partial settings errors, empty env keys, heterogeneous markers, empty-dir
file removal, unset PATH, invalid-UTF8 excludes, inline-parent retirement, and
non-array/inline-value TOML marker edits; the implementation was corrected
without weakening those assertions.

Final focused command:

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/sessionmcp ./internal/rusthash
```

Observed result: sessionmcp PASS 3.847s; rusthash PASS (cached, independently
observed race PASS 1.245s and 1.234s earlier). No full application, native agent,
MCP tool dispatch, or daemon-composition pass is implied by this leaf gate.
