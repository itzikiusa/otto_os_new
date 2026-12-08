# Session domain and persistence — partial feature migration

Source: `crates/otto-core/src/domain.rs` (Session/SessionKind/SessionStatus and the exact 26 background sources); `crates/otto-state/src/sessions.rs`; `crates/otto-state/src/convert.rs`.

`internal/sessionmodel` is the shared domain leaf. Session event payloads retain public aliases to it, so persistence does not depend on the event bus and there is no competing Session schema. Enum parse/JSON behavior, clone ownership and field names are preserved. BackgroundSources returns a copy of the source constant list. A connection is never a foreground agent; agent metadata source is background only when it is a string exactly matching the source list.

The repository uses an explicitly supplied state.Store. It never opens a default profile, starts a PTY, adopts a holder, reads a transcript or deletes any filesystem path. Tests use disposable SQLite profiles only. Set-based recovery is a DB transformation, not evidence that agent recovery/adoption is implemented.

## Source method mapping

| Source method | Go implementation | Behavior |
| --- | --- | --- |
| new / pool | New / Pool | Caller-owned shared store |
| workspace | Workspace | Existing real workspaces repository |
| project_context | ProjectContext | Source metadata-ID validation; injected real resolver required for a reference |
| network_profile | ValidateNetworkProfile | Validation portion only; full typed profile resolution remains pending |
| create / get | Create / Get | Validators before INSERT; running state; ULID; timestamps; source row conversion/errors |
| list_by_workspace | ListByWorkspace | Oldest-first by created_at |
| open_agent_titles | OpenAgentTitles | Narrow lowercase-title projection of unarchived agents |
| list_by_workspace_for_user | ListByWorkspaceForUser | Creator/owner scoped |
| list_filtered | ListFiltered | All source SQL predicates, newest-limit subquery returned oldest-first, empty scopes/IDs/zero limit stay empty |
| visible_ids | VisibleIDs | Unarchived foreground + connection + channel rows, optionally owner scoped |
| list_title_candidates | ListTitleCandidates | Claude/Codex provider-ID rows; excludes exited, archived, settled user/provider title source |
| list_all | ListAll | All workspaces/statuses/archived, newest first |
| auto_archive_candidate_ids | AutoArchiveCandidateIDs | Bounded ID keyset; clamp 1..256; no process eligibility claim |
| update_status | UpdateStatus | Writes status and last activity; persistence imposes no extra transition policy |
| update_status_keep_activity | UpdateStatusKeepActivity | Does not move idle clock |
| mark_dormant_except | MarkDormantExcept | Two source set-based UPDATE RETURNING statements; retained holder IDs untouched; no last-active writes |
| set_provider_session | SetProviderSession | Attribution generation bump after successful write |
| set_transcript_path / transcript_path | SetTranscriptPath / TranscriptPath | Persists/reads path strings, never opens those paths |
| transcript_paths_for_workspace | TranscriptPathsForWorkspace | ID/optional-path projection |
| browser_session_cwds | BrowserSessionCWDs | One JSON-array membership query and source browser flag predicate |
| find_by_provider_session | FindByProviderSession | Optional matching session, no invented uniqueness |
| provider_session_ids | ProviderSessionIDs | Every non-null ID, no added status/archive filter |
| set_title / set_meta | SetTitle / SetMeta | Direct source updates |
| merge_meta | MergeMeta | Atomic SQLite RFC7396 patch; non-object previous meta becomes {} |
| replace_meta_keys | ReplaceMetaKeys | Two patches in one UPDATE; object-valued keys replaced atomically; immutable account keys rejected; project/network references revalidated |
| set_archived / touch / delete | SetArchived / Touch / Delete | Source writes; Delete bumps attribution generation |
| list_active_since | ListActiveSince | Unarchived, inclusive activity cutoff, newest first |
| list_idle_channel_sessions | ListIdleChannelSessions | Excludes working agents, oldest activity first |
| list_archived_channel_sessions_older_than | ListArchivedChannelSessionsOlderThan | Archived channel agents past cutoff |
| list_prunable_agent_sessions | ListPrunableAgentSessions | Agent + provider ID + exited/reconnectable, includes archived |
| list_usage_labels | ListUsageLabels | Narrow label/source projection, unfiltered |
| list_usage_attribution | ListUsageAttribution | Narrow provider/CWD/ID projection, unfiltered |
| count_by_provider | CountByProvider | Workspace/provider count |
| list_live_by_meta | ListLiveByMeta | SQL workspace/kind/meta filter; JSON path bound instead of interpolating runtime input |
| unarchived_cwds_under | UnarchivedCWDsUnder | Distinct directory-boundary paths, any status, unarchived only |
| attribution_generation | AttributionGeneration | Process-wide monotonic atomic generation; insert/provider-ID/delete writes |

Source zero-row UPDATE/DELETE operations succeed; Get and TranscriptPath on a missing row return NotFound("session"). SQL failures map to core Internal with the source context prefix; driver-specific diagnostic text differs between sqlx and Go's SQLite driver. Timestamp storage mirrors chrono UTC +00:00 with 0/3/6/9 fractional digits because these columns are compared as TEXT. Existing timestamps are parsed and normalized to UTC domain values.

## Explicit pending boundaries

ProjectContext and network-profile selected-resolution depend on other features. This package implements metadata-ID shape checks and mandatory validators before Create/ReplaceMetaKeys. A referenced feature with no configured resolver returns an explicit Internal error; it never pretends the reference resolved. Injected resolvers must supply the source workspace, archival and endpoint/context validation. Full Project and NetworkProfile repositories and the NetworkProfile-returning public delegate remain pending. Workspace resolution uses the existing implementation.

The source development-only OTTO_TEST_DB_SLEEP_MS latency hook is not enabled by this production Go repository. Real terminal latency/adoption checks await their own PTY implementation. Negative Go time.Duration inputs cannot represent source unsigned Duration; they are normalized to zero. No endpoint, owner authorization layer, background pruner/auto-archiver, process state machine, or filesystem cleanup is implemented here. No daemon boot or copied-profile startup integration is added.

## Verification

The coordinator observed red tests for missing sessionmodel and sessionsrepo implementation before production code, then confirmed `go test -race ./internal/sessionmodel ./internal/sessionsrepo ./internal/events` PASS (1.287 / 7.413 / 1.460 s respectively). Events reruns because its Session payload now aliases the shared leaf. Tests cover source enums/classification, CRUD and source errors, attribution invalidation, atomic concurrent metadata merges/replacement, all targeted queries, SQL filter paging/owner/foreground semantics and source index use, recovery stamp/keep/status/activity rules, and fail-closed feature validators.

### Chrono timestamp adapter

`Session.CreatedAt` and `LastActiveAt` now use the existing `chronotime.Time` rather than `time.Time`. Repository reads retain source `convert::ts` strict RFC3339 parsing; leap seconds and minute-offset leap identity survive SQL reads and session JSON. JSON retains Chrono serde's relaxed extended/negative-year grammar and AutoSi 0/3/6/9 precision. Extended-year SQL remains rejected by the source strict parser even though Chrono serde accepts those years; the adapter deliberately preserves that distinction. Storage uses `Time.RFC3339()` with explicit +00:00, including leap/extended-year formatting, without a lossy native-time conversion.

`AutoArchiveCandidateIDs` accepts a Chrono cutoff and channel-age cutoffs use checked Chrono delta arithmetic. No production path converts leap timestamps to Go native time. The old year-2000 fixture assertions use an explicitly checked `ToTime` helper only for their ordinary timestamps. A lifecycle identity fixture demonstrates that a leap instant and the ordinary next second remain ordered/distinct even when Chrono's known-leap-only midnight subtraction produces equal elapsed duration.

The timestamp regression fixtures first failed on AutoSi output and leap/extended JSON plus persisted leap rows. After the adapter, scoped `GOMAXPROCS=2 dev/go test -p 2 ./internal/sessionmodel ./internal/sessionsrepo` passed: sessionmodel 0.222 s and sessionsrepo 2.141 s. Owned-package formatting also passed. No shared Chrono API, schema migration, manager lifecycle implementation or original source was changed by this adapter.
