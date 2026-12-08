# Workflow HTTP Phase 3 checkpoint

This slice implements 31 source workflow method/path bindings over actual stores
and the five-kind driver. It does not mount the daemon. Generation is deliberately
unregistered until its actual orchestrator dependency is supplied; scheduled-task
conversion remains the scheduled-task owner's separate router. No unsupported
node receives a successful replacement result. The other 21 catalog kinds still
fail explicitly when the limited runtime reaches them.

## Retained verification

```
GOMAXPROCS=2 dev/go test -p 2 -race -json ./internal/workflowhttp ./internal/workflows -count=1
```

Final exit 0: **workflowhttp 7.392s; workflows 9.745s**. Output is
`phase3-race.jsonl`, SHA256
`7612a3604e47169863dcc9b4fa20567e5b3e4228d271b8bae027ee4cd76a3079`.
There are **77 passing test events**, including subtests and existing workflow
package tests. These are package race-test times, not a full build, application
benchmark, daemon integration test or UI run.

Initial RED: undefined Handler/Options/NewPolicy/New; existing workflows passed
5.360s. Tests then exposed real source mismatches: exact restart error wording,
null webhook token mistaken for a string, malformed lone-surrogate webhook body
returning 500, duplicate cancel announcement, untrimmed ReviewMode, scalar/array
session metadata mistaken for read-only, noncanonical cursor acceptance, method
fallback bypassing auth, encoded scratch workspace admission, templates' special
View policy, trigger spec insertion order, JSON instead of empty scratch 404,
version path extraction/normalization, invalid-UTF8 path rejection and HEAD
extractor bodies. Final tests retain these cases. Test-only setup corrections
included a missing brace, string-only repos declarations that the source parser
intentionally ignores, and an author assertion that needed the actual DB's
updated_by column rather than a nonexistent public DTO field.

Fixtures use private migrated SQLite databases/files, actual Store/Triggers/
Progress/Service/Workspaces/Git Store, actual access repositories and typed session
rows, actual event bus and actual budget rules over an empty fixture spend source.
No embedded usage engine is claimed by that fixture. Requests use the actual
handler with httptest recorders; no listener/network request was opened. No Git,
provider, commercial CLI, native application, original daemon or user profile was
executed. Registered-repo checks in tests are real database/temporary-directory
checks, not Git subprocess assertions. The private FIFO/symlink files test bounded
filesystem transport without external commands.

## Frozen public construction seam for coordinator composition

```
New(Options) (*Handler, error)
NewPolicy(*state.Store) Policy
(*Handler).Handles(*http.Request) bool
(*Handler).ServeHTTP(http.ResponseWriter, *http.Request)
(*Handler).Close()
```

Options requires these actual borrowed dependencies:

- Store `*workflows.Store`, Triggers `*workflows.TriggersStore`, Progress
  `*workflows.ProgressStore`, Service `*workflows.Service`. The exact store
  instances must be the instances owned by the supplied service and share its DB.
- Workspaces `*workspaces.Repo`, Git `*gitservice.Store`, Events `*events.Bus`,
  selected DataDir string, actual Resolve authentication function and Policy.
- Optional GitOptions `gitservice.Options` supplies the existing hardened local
  runtime for linked-worktree preflight. Optional Now is a testable clock;
  production defaults to time.Now. No generic node executor or canned generator.

Policy uses actual access.RoleChecker, access.GrantsRepo and sessionsrepo.Repo.
Its Authorize/Workspace interface is for the host boundary; production composition
must use NewPolicy with the same actual selected Store, not an allow-all policy.
Missing/typed-nil mandatory dependencies and mismatched service/store identities
are rejected. No constructor executes copied pending rows or starts consumers.
The handler borrows the service/bus/DB; Close fences/drains handler requests only.
Coordinator drains HTTP first, closes Service, then dependencies/DB. A closed
handler rejects admission. In-flight admitted execution survives request context
ending because the existing real Service owns its lifetime.

The Service constructor remains unchanged from Phase 2. Root must inject the
actual usageRuntime.budgets after composing usage, and close workflows before the
usage engine. The five kinds do not consult spend in source; this is not budget_gate
coverage. The initial slice needs no manager/provider process. Generation and
future agent nodes require actual Orchestrator/Manager/AgentRuns/provider/skill/
Git/context hosts under separate review.

## Source bindings and behavior

`phase3-coverage.json` maps all 32 source route entries to exact Go registration
lines (31 implemented, generator intentionally pending) and retains the conversion
exception. Full route descriptions/provenance are in
`../workflows/PHASE3_PLAN.md` and `testdata/phase3-plan-source.json` there.

`http_test.go` directly probes all registered methods through actual persistence
or execution, including full/version-summary/exclusive paging, restore, template
copy, graph validation, trigger preview/CRUD, actual five-kind run/detail/progress/
node/checkpoint/context files, cancel/retry, atomic webhook idle admission and
persisted approval CAS. Template/catalog metadata still contains unsupported
runtime kinds, as required; metadata visibility is not execution support.

Source auth layering is retained: protected Resolve, decoded scratch guard before
feature policy, credential/read-only/share/MCP guards, feature grant and handler
workspace role. Registered-route method fallback authenticates before 405.
Node-types is catalog-exempt after authentication; templates always uses View.
For other workflow family routes source policy.rs uses method==GET, so HEAD needs
Edit even though it executes the GET handler with no response body. Read-only
sessions still cannot call validate/preview POST. Graph-present PATCH, restore,
approval and partial/retry bypass of upstream approval gates retain distinct human
checks. Actual managed session metadata parsing fails closed on missing/corrupt
rows, while valid non-object metadata is not automatically read-only. Workspace
role and feature capability remain independent.

Raw request DTOs use existing shared workflow Parse* helpers before ordinary
assignment; body cap2MiB/content-type/plain422-vs400 extraction remains intact.
Optional JSON restore behavior is preserved. Query extraction visits known fields
in source order, tolerates malformed unknown form escapes, rejects duplicate known
fields and handles signed-i64/usize diagnostics and ranges. Cursor is source
run/generation/offset-bound, unpadded canonical URL-base64 with 4096-char cap;
whitespace, negative offsets and foreign run identity are rejected. Numeric version
paths retain Axum's tuple-index-i64 rejection and normalize displayed version
numbers. Invalid-UTF8 captured path segments reject before handler extraction.

The raw path formatter is grounded in the **installed source-selected Axum0.8.9**
`src/extract/path/{mod,de}.rs`; upstream file hashes/version-lock source are retained
in the coverage packet. No Rust oracle was built for these HTTP extractor cases;
these are static source-grounded expectations with actual Go regression tests.
Existing DTO/cadence/expression source differential oracles remain the separate
Phase2 evidence, not an HTTP extractor oracle.

Manual input strips origin/channel/chat/thread impersonation; webhook input also
strips destinations/location/targets and copies only trigger-owned defaults.
Invalid source JSON webhook bodies become null before scalar/payload normalization.
Webhook tokens are random32bytes/64hex only when no string token exists; source
empty strings are strings, null is not. Trigger Value insertion order is preserved.
Preview validates and computes five dates without persistence; pause alone retains
updated_by, spec edits update the author. Schedule/event/chat consumers are absent.

Location preflight reads actual registered repositories across any workspace and
validates explicit repo_id/working_directory/declarations. It does not add GitView
or repo-workspace membership requirements the workflow source lacks. The separate
repodirectory Resolver has those extra authorization semantics and is therefore
not a compatible replacement. Canonical/deepest-existing-ancestor rules, registered
repo descendants and hardened Git common-dir fallback mirror
`otto-workflows/src/location.rs`; only a root human manual run gets the existing
absolute host-directory exception. **The linked-worktree/Git fallback and root
host-directory branch were not executed by this worker**; the coordinator must
run their disposable-repository/native lane before claiming them verified.
Requested actual repo/Jira preparation still fails explicitly in the five-kind
runtime because its actual preparation host is not installed yet.

Run context transport authorizes the run's workspace before resolving files,
returns relative paths, confines lexical/canonical targets, hides broken/escaping
links, denies credential names for non-root, and reads regular files with
O_NOFOLLOW/O_NONBLOCK. Limits400KiB+1/8KiB NUL probe, shared lossy UTF8 and boundary
clipping are tested. The source language table is kept separate from broader
/filesystem hints. Progress/full detail derive context_dir only where source does;
list summaries do not stat every context directory.

## Explicit remaining obligations

All 389 original source case entries, 1268 Rust assertion sites and 92 TypeScript
declarations remain **pending exact assertion mapping** in the immutable inventory.
The coverage packet adds related Go test groups, not completed source assertions.
All31 method coverage is a bounded handler/persistence checkpoint, not exhaustive
source behavior proof. In particular:

- No actual daemon registration, lifecycle integration, real-token transport,
  websocket workspace/revision delivery, browser/device or original UI assertion
  run occurred. Root owns those lanes and the live-profile startup/adoption gate.
- No generator, scheduled-task conversion, live human_approval wait, budget_gate,
  delay or other 21 node families is implemented by this slice. Approval HTTP
  tests use genuine persisted pending-gate records; the driver does not fabricate
  a human_approval node that waits successfully.
- No schedule/event/chat consumers, result delivery, retention filesystem cleanup,
  worktree provisioning/reaping or actual process-restart recovery is mounted.
  Recovery/ResumeQueued order and borrowed dependency shutdown remain root's work.
- Native linked-worktree/probe behavior, host-directory exception and exact OS
  permission/IO error spellings need their respective platform/source lanes.
  Host Go timezone data can differ from source chrono-tz outside retained cases.
- No whole-app build, resource, latency or performance target is claimed.

Next review remains delay/budget_gate/human_approval, then real context/agent host
families as prioritized in the accepted plan; no additional node starts here.
