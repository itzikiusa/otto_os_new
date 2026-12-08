# Registered repository directory and reference resolver

This is the concrete port of `otto-server/src/repo_directory.rs`, using the
actual shared Go GitStore, workspace repository, grants and role checker. It
launches no daemon, provider, watcher or background task. Source snapshots are
identified by SHA-256 in PROVENANCE.json; the original source is read-only.

## Host API

```go
resolver, err := repodirectory.New(repodirectory.Options{
    Store: store,
    Sessions: manager, // Get(ctx,id) returns sessionmodel.Session
    Git: gitservice.Options{Lifecycle: lifecycle, Environment: capturedEnv},
    LookupEnv: capturedLookup,
})
resolved, err := resolver.Resolve(ctx, credential, reference, workspaceFilter)
// resolved.Entry.Repo.ID / WorkspaceID are canonical actual stored values.
// resolved.Label() is "name (workspace: X)" for source approval prompts.
```

The resolver borrows Store and Sessions and has no Close method. Each checkout
fallback constructs and closes its concrete hardened LocalGit command owner.
The host should cancel its normal request/lifecycle context before closing the
borrowed manager/store. Manager.Get delegates to the actual sessions repository;
that repository also directly implements SessionReader for no-process tests.

`ResolveIn(ctx,credential,*CallerSession,reference,workspaceFilter)` exposes the
same source core when the session was already read. `Visible(ctx,user,pin)` is
cross-workspace discovery. `Entry.Row(current)` returns exactly the eight compact
source JSON fields, including null remote/provider and the current marker.
`SortForListing` puts the current workspace first, then uses Rust-style full
Unicode lowercase for workspace/repository ordering. Pure `Match`,
`NormalizeRemote`, and `NormalizePath` use the source lexical matching rules;
Match/NormalizePath receive an explicit LookupEnv for deterministic home expansion.

Visibility requires Git:View and workspace Viewer on the repository's OWN
workspace. Root retains the source role/feature bypass even when native root
authority is withheld. Resolve narrows to a nonempty MCP workspace pin, refuses
a conflicting explicit workspace filter before visibility, and uses the
EFFECTIVE user. Session lookup prefers managed_session_id to mcp_session_id,
including a stale managed id; lookup errors suppress cwd inference. A provided
workspace filter takes preference over the session's workspace for tie breaking.
There is no extra "current workspace", filesystem-root or home fence.

Matching priority: exact id, containing registered path (deepest ORIGINAL byte
length), normalized remote/owner-repo suffix, then ASCII-insensitive name. A
remote-like reference only falls back by name when that repo has no recorded
remote. Normalized paths expand only ~ and ~/, preserve '..' and symlink spelling,
refuse ~otheruser, and trim trailing '/' without checking disk. Therefore a
registered missing path still resolves directly, as in the source. Only the
unregistered-checkout fallback checks absolute path + metadata existence before
local Git toplevel/remote lookup. It resolves only back into the visible set.

The origin command is exactly `remote get-url origin`; this honors
url.*.insteadOf. The existing Go LocalGit.RemoteURL currently reads raw config,
so the resolver calls RunRead with the exact source argv instead of silently
changing this behavior. Neither command contacts a remote. Toplevel/remote errors
become no match; grants/list errors propagate, per-workspace role errors hide
that workspace, and workspace-name read errors use its id as the label.
Conflict/not-found errors retain source candidate descriptions, 25-row limits,
near misses, counts and guidance; invisible repositories never enter that pool.

## Source test mapping

| Source Rust test | Go behavior test |
| --- | --- |
| normalize_path_expands_only_the_callers_home | TestSourceNormalizePathOnlyCallerHomeNoCanonicalization |
| normalize_remote_unifies_https_ssh_and_scp_spellings | TestSourceNormalizeRemoteSpellings |
| resolves_by_id_path_remote_and_name | TestSourceResolveByIDPathRemoteName |
| remote_like_refs_never_fall_back_to_a_repo_with_a_different_remote | TestSourceRemoteLikeNeverPicksDifferentRecordedRemote |
| ambiguity_is_reported_unless_the_callers_workspace_settles_it | TestSourceAmbiguityAndWorkspacePreference |
| not_found_lists_near_misses_or_what_is_available | TestSourceNotFoundNearMissAvailableAndCandidateCap |
| resolves_a_repo_registered_in_another_readable_workspace | TestSourceCrossWorkspaceAndSessionCWDFallbackActualStore |
| resolution_never_crosses_into_an_unreadable_workspace | TestSourceCannotResolveUnreadableWorkspaceOrWithoutGit |
| a_workspace_pinned_token_cannot_resolve_outside_its_pin | TestSourcePinnedMCPResolutionNeverLeaksOutsidePin |
| listing_puts_the_current_workspace_first | TestSourceListingSortAndCompactRows |

Additional tests cover current/MCP session precedence, effective identity,
root-withheld visibility, missing registered paths, source Unicode vs ASCII
matching distinction, workspace-name fallback, actual corrupt-row errors and
pin/filter error ordering. A regression observed RED showed non-tilde paths
incorrectly consulting HOME; corrected to the exact lazy source expansion.

Expected missing-API RED was observed before production. Final owned bounded
race gate passed in 2.501 s with the coordinator Git gate explicitly disabled.
Tests use migrated temporary SQLite, real repository/session/workspace rows,
private directories and manually materialized minimal empty checkout metadata.
No worker Git CLI, remote, credential, installed state or user checkout was used.

## Coordinator-only actual checkout gate

The following gate was AUTHORED BUT NOT RUN by the worker. An ordinary invocation
explicitly skips it. The coordinator must choose an actual absolute Git binary;
all commands run against fresh private directories with a private HOME and no
network operations:

```sh
OTTO_REPODIRECTORY_GIT_TEST_BIN=/explicit/existing/git GOMAXPROCS=2 \
  dev/go test -race -p 2 -tags sqlite_fts5 ./internal/repodirectory \
  -run '^TestCoordinatorReadOnlyCheckoutFallback$' -count=1 -v
```

It checks an unregistered clone with local insteadOf rewriting, cwd inference
across workspace boundaries, canonical toplevel through a symlinked parent,
and an existing non-checkout miss. This remaining gate is distinct from worker
SQLite/pure evidence; no actual fallback-execution pass is claimed here.

HTTP directory/resolve wrappers and daemon/MCP mounting are not owned here.
Notably the source HTTP directory wrapper calls visible_repos without a pin;
MCP's governed list_repos filler separately injects a missing workspace_id from
its pin. This package does not invent HTTP admission or duplicate that tool
filler. A workflow's root-human manual host-directory exception is a different
source location policy and is not added to this registered-repo resolver.
