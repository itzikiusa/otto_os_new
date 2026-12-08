# Shared activity state

Source pinned at `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`:
`crates/otto-state/src/activity.rs` and `otto-core/src/domain.rs:580–797`.
The shared domain leaf is `internal/activitymodel`; event aliases preserve the
existing `TrailRecord`/`AgentTaskRecord`/enum names and wire fields. There is no
activity dependency on sessionmanager, events, HTTP or daemon composition.

The repository implements every source public operation:

| Source operation | Go implementation | Behavioral verification |
|---|---|---|
| new / normalize_title | New / NormalizeTitle | actual state construction; full Unicode lowercasing after whitespace collapse |
| append_trail / get_trail | repository.go | owned ULID/timestamp, detail roundtrip, missing-row error and corrupt detail refusal |
| list_trail | repository.go | newest limited tail returned oldest first; negative SQLite limit; session separation |
| prune_trail | summary.go | per-session newest cap; source candidate/index/boundary queries, 500-row chunks and25ms yield |
| workspace_summary / workspace_summary_for_user | summary.go | private per-owner session summaries; stable session-id ordering and complete admin view |
| list_tasks / replace_tasks | tasks.go | stable user row IDs/source, normalized title adoption, removed agent rows, surviving user rows after plan |
| upsert_task | tasks.go | native identity retains user row and changes requested status |
| insert_user_task | tasks.go | source=user, pending nudge, description and last position |
| pending_nudges | tasks.go | global/scoped pending lists, source created_at/id ordering |
| claim_nudge | tasks.go | eight real concurrent writers produce exactly one winner |
| unclaim_nudge / mark_nudged | tasks.go | restore pending state or persist nudged timestamp |

Source quirks are retained: full-plan matching uses ext-id equality OR normalized
title (even when incoming/existing ext ids differ); user rows keep source and
nudge fields when adopted; incremental updates first prefer native id, then only
an ext-id-less same-title row; storage TaskStatus parse accepts done/canceled
aliases while JSON enum decoding rejects those aliases. Summaries include all
task rows but only shown sessions' trail timestamps (foreground or channel,
nonarchived) through the source generated-column predicate. Auth decisions remain
at the service/HTTP boundary; the explicit owner-scoped aggregate prevents the
non-admin API from loading other users' activity.

All dates use `chronotime.Time`. JSON retains Chrono leap/extended-year identity;
SQL decoding uses strict RFC3339, as source convert::ts does. Structured detail is
parsed through the shared source JSON validator and is never silently discarded.
Deleting a session cascades both tasks and trail via the existing migrations.
No schema changes or migration rewrites were made.

Observed test-first RED: missing model enum/record/parser and repository symbols.
`GOMAXPROCS=2 dev/go test -p 2 -race ./internal/activitymodel ./internal/activityrepo ./internal/events`
passed model1.252s / repository1.893s / events1.290s. The subsequent combined
manager integration run passed repository1.935s and events1.311s. Every database,
actor and workspace is a disposable private fixture. The tests do not open any
user profile or launch an agent CLI.

Full source retention-scale/query-plan and cross-feature HTTP authorization
acceptance remain integration work; these bounded tests do not claim those
measurements. The manager's optional Activity dependency records lifecycle and
user/agent messages to this actual DAO and emits source TrailAppended events.
