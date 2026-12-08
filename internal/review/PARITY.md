# Code-review port: core, persistence, owned runtime and HTTP groundwork

Source: pinned `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`.
This package now includes pure core, SQLite persistence, an explicitly constructed
owned session runtime, and the HTTP bindings listed below. Importing it activates
nothing. The host must provide actual services and owns daemon mounting. All
worker execution was limited to private pure/file/SQLite tests; root alone runs
the tagged private Git/PTY cases. No real profiles, commercial CLIs or user repos
were used. This is not whole Review parity.

## Physical interfaces

- `RenderDiff(gitservice.DiffResponse, cap)` preserves whole-file byte caps,
  binary/oversize/provider omission markers, omitted filenames, provider
  truncation and partial-run resolution refusal. The source comment says
  characters, but source `String::len()` implements a byte cap.
- `DefaultConfig`, `ModeSource`, timeout/budget helpers, `WorkflowReviewConfig`
  and `WorkflowReviewConfigFromJSON` preserve source defaults, provider order
  and duplicates, model selection, absent versus stored execution mode,
  reviewer-specific guidance and summarizer overrides.
- `ExpandAgentRuns` implements source fan-out and orchestrator expansion.
  Skill resolution uses the actual `contextengine.Library`, then actual
  compiled product/bundled skills, then **caller-captured** home. Library
  references are sorted; global-Claude fallback includes only `SKILL.md`.
  Passing empty home disables that last lookup; no real HOME is discovered.
- Source prompt literals are in `prompts_source.go`, with source SHA256. Rust
  escaped newlines and Unicode escapes were decoded from source; prompts were
  not rewritten. Orchestrator token replacement is one pass so inserted user
  braces cannot become format placeholders.
- `ParseDraftComments` uses the shared typed Serde parser, preserves required
  body/default severity, optional structured fields, array-level rejection,
  fences/prose extraction and the source inverted-bracket guard. This is the
  **summarizer draft parser**, not `session.rs`'s separate lenient raw finding
  parser.
- `DeterministicSummary` implements source SHA256 path/10-line-bucket/body
  dedupe, full Unicode lowercasing, severity/agreement/location order,
  enriched output shape and no finding-count truncation. Source comment
  claiming a 20-item cap is stale; executable source has no cap.
- `ReviewerSlots()` captures `OTTO_REVIEWER_CONCURRENCY` once for the process.
  `ReviewerPool.Acquire(ctx)` returns an idempotent release function; queued
  cancellation does not leak permits. It uses existing x/sync's fair weighted
  semaphore, not one allocation per permit. Source Tokio's 64-bit maximum
  permit count (`usize::MAX >> 3`) is preserved. This is actual admission and the owned runtime now acquires it inside each
  reviewer worker.
- `AnchoredLineText` reads UTF-8 once per run/cache, rejects source absolute
  and parent components, retains ordinary symlink following, and preserves
  Rust CRLF versus lone-terminal-CR line semantics. `ExcludeOttoDir` appends
  missing ignore text without replacing original bytes (even invalid UTF-8),
  resolves linked-worktree `gitdir`/`commondir` using files only, and preserves
  OS symlink/parent resolution via shared `transcript.JoinPath`.
  `AppendToReviewFile` writes source local markdown format with best-effort
  exclusion. All tests use private filesystem roots.

## Actual SQLite repository

`NewRepository(*state.Store)` borrows the existing migrated store and owns no
DB lifetime or tasks. All 29 public source `ReviewsRepo` methods are present:

| Source family | Go methods |
|---|---|
| Creation/status/recovery | `CreateReview`, `SetStatus`, `TryBeginRerun`, `FailRunning`, `FailOrphanedAgents` |
| Agent snapshots/atomic claims | `SetAgents`, `SetAgentAt`, `ClaimAgentRetry`, `ReviewStatus`, `ReviewAgents` |
| Reads/projection | `GetReview`, `ReviewHead`, `RecentHeadsInWorkspace`, `LatestForPR`, `ListForPR` |
| Comments | `AddComment`, `GetComment`, `SetCommentState`, `DeleteDraftComments`, `EditUnpostedComment`, `ClaimCommentPost`, `ReleaseCommentPost` |
| Durable retry artifacts | `SetAgentPrompt`, `GetAgentPrompt`, `SetDiff`, `GetDiff`, `SetRunContext`, `GetRunContext`, `DeleteRunArtifacts` |

The private comments loader is also ported. SQL preserves atomic
`json_replace` updates, reviewer-versus-summarizer retry exclusion, cancelled
review protection, guarded comment restoration/editing, once-only post claims,
separate artifact deletion order and source heads-without-comments queries.
No new migrations or alternate storage are introduced. `u64` PR numbers and
indices retain source two's-complement SQLite casts; comment line reads retain
source `i64 as u32` behavior. `summary_fallback` is derived from typed agent
rows. Malformed agent arrays fall back to empty, while boot recovery skips
such malformed arrays rather than inventing replacement rows.

Typed `AgentConfig`, `Config`, `Finding`, `AgentState` decoders use the shared
Serde schema parser for required/default/null/duplicate/enum/u32/u64 behavior;
legacy missing vector fields become nonnil empty arrays. Stored timestamps use
`chronotime.Time`, including leap seconds, full range and AutoSi formatting.
`core.Error` maps missing DB rows to NotFound and other DB failures to Internal.
Native SQLite driver diagnostic wording and invalid-stored-timestamp sentinel
wording are not certified identical to sqlx/chrono diagnostics. HTTP extractor
error precedence and route-specific validation are not implemented here.

## Source assertions and evidence

`testdata/source-cases.json` is the explicit source-case map, including hashes,
line anchors, mapped Go groups and pending cases. Reproduce the read-only map
with `python3 internal/review/testdata/map_source_cases.py` from the destination
root. It inventories 26 engine + 4 fallback + 18 session + 3 summarizer + 3
worktree + 14 repository source groups. This slice maps 25 engine, 4 fallback
and 14 repository groups; a group map is not a claim that source Rust ran or
that every literal assertion is counted independently. Additional regressions
cover typed defaults/null/duplicate rejection, u64 timeout preservation,
actual concurrent SQL row updates, private-FS skill precedence, source symlink
semantics, lone CR lines, single-quote diff headers and permit cancellation.

Actual observed test-first failures were retained locally:

- `/tmp/otto-review-core-red.log`: missing initial pure APIs.
- `/tmp/otto-review-lenses-red.log`: missing expansion/prompt APIs.
- `/tmp/otto-review-dto-red.log`: source vector defaults and lone CR mismatch.
- `/tmp/otto-review-repository-red.log`: missing repository APIs.
- `/tmp/otto-review-files-red.log`: missing source file APIs.
- `/tmp/otto-review-slots-red.log`: missing reviewer admission APIs.
- `/tmp/otto-review-paths-red.log`: actual symlink/parent resolution mismatch.
- `/tmp/otto-review-quote-red.log`: actual lone-quote diff-header panic.

Final bounded race command:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/review -count=1
```

Final observed result: **PASS 2.897s**, exit 0; log
`/tmp/otto-review-final-green.log`. Earlier milestones
passed 1.274s (initial core), 1.288s (lenses), 1.297s (DTOs), 2.868s (repository)
and 2.987s (file helpers). These are private pure/SQLite gates, not real-agent
or application performance measurements.

## Remaining source boundaries

- `session.rs`: lenient/coercing raw finding parser, result-file watches and
  merging, per-lens attempts/cleanup, transcript prompt-land detection, sibling
  coverage, session security metadata, retry/recovery, real manager lifecycle.
  Only its pure slug sanitization is reused in this slice; its 18 source test
  groups are explicitly pending, not credited from a slug-only assertion.
- `summarizer.rs`: real provider/session publication, timeout/cancellation,
  cleanup and result-attempt isolation (three pending source groups).
- `worktree.rs`: PR head materialization, SHA identity and teardown (three
  pending source groups); no git commands were executed by this worker.
- Server module routes: actual workspace authorization, config/preset/binding
  resolution, start/local start, handoff, retry/stop/cancel, findings lifecycle,
  merge-readiness, forge approve/decline/post and local note orchestration.
  Source `routes.rs` and UI `api/types/review.ts` were inspected; they are not
  mounted. `events.ReviewChanged`, real `providerresolve.Resolver`, shared
  `agentrun.Service`, `sessionmanager.Service` and git services already exist
  and must be composed with their actual ownership contracts, not fake runners.
- The one pending engine group asserts all cancel flags register before any
  staggered session starts. A test-only spawn-plan imitation would not prove
  actual runtime order, so it remains pending until that loop is implemented.

No whole-review, HTTP, runtime, full-application or score certification is made.

## Continued runtime work (in progress)

The next slice is now physical: `session_core.go`, `session_runner.go`,
`summarizer.go`, `worktree.go`. The ledger now maps all 18 source session helper
cases and all three source summarizer protocol cases. Those original cases are
pure/file-backed or injected lifecycle tests; this does **not** certify the
whole session runtime from their names alone. The SHA-only worktree source case
is locally verified; its two real git cases are staged under
`otto_review_runtime` for root execution, with no worker child execution.

`NewSessionRunner` requires actual `*sessionmanager.Manager`, `*agentrun.Service`,
`*Repository`, `*meta.Registry` and an explicit artifact directory. `Run` creates
and submits real read-only/no-project-settings sessions, updates only its own
agent JSON index, uses the existing pending-aware shared result watcher, and
uses the actual shared recovery loop. `StopSessions` performs actual resumable
suspend versus kill. Its canceled-admission local test creates no process.
`SharedStates` owns initial data and every snapshot, including finding pointers.

`SummarizerAttempt` owns a fresh private completion directory per attempt.
`DriveSummarizer` ports publication-before-return and unconditional published
session retirement on error/cancel/deadline. Its accepted Go turn worker is
joined before scratch deletion, because dropping a Rust future has no direct
Go goroutine equivalent. Local barriers prove this ownership adaptation. The
full concrete summarizer orchestration is still pending; injected protocol
callbacks are not reported as actual CLI evidence.

Shared narrow additions: `skills.CopyBundledInto` copies the complete actual
embedded package with source destination guards and shell executable modes;
`agentrun.WatchRequest.TimeoutSeconds` retains source full u64 timeout range
using per-sample monotonic seconds/nanoseconds accounting. Nil retains the
existing Duration deadline path. Actual full-uptime centuries are not measured;
synthetic monotonic samples prove large-counter and nanosecond boundaries.

Observed continuation gates:

- Session helpers full private race: PASS 3.031s before managed additions.
- Managed helpers + skills: PASS 3.222s / 1.236s.
- Concrete session runner + all review tests: PASS 3.608s.
- Shared watcher pure boundary/legacy guard race: PASS 1.430s.
- Tagged runtime fixtures compile-only: PASS 0.279s / 0.279s, no children run.

## Owned runtime checkpoint (not a mounted feature)

`Runtime` now requires concrete review/user/workspace/git/finding/audit stores,
manager, shared agent runner, provider registry/resolver, captured trust/library,
settings, event bus and proof service. Its accepted operations join before
`Close` finishes; host shutdown order is Runtime → shared runs → manager → Store.
Every reviewer cancellation context is registered before dispatch, the shared
fair reviewer pool is acquired inside each worker, and cold starts retain the
source 1500 ms stagger. The timeout begins after the worker acquires its slot.
Owned cancellation also releases queued workers, rather than leaving Go tasks
waiting behind a borrowed semaphore during shutdown.

The runtime includes source settings/preset/repo-binding precedence, complete
skill packages in both native and neutral views, the exact source reviewer
prompt, fatal diff materialization, managed summarizer publication/cleanup,
strict result validation and deterministic fallback. Draft persistence uses the
actual findings/audit stores and source anchor/fingerprint disambiguation; absent
resolution is gated by complete coverage, checkout, local paths and branch. Proof
assembly calls the actual shared `WorkItemReview` service. Whole-review Cancel
kills sessions; normal completion retirement may suspend resumable sessions.
The stored resumable-session Cancel regression first failed as `reconnectable`
before this distinction was fixed.

Observed owned-runtime private gate:
`GOMAXPROCS=2 dev/go test -p 2 -race -tags 'sqlite_fts5 otto_review_engine_tests' ./internal/review -count=1`
PASS **5.411s**, `/tmp/otto-review-runtime-all-private-race.log`. This executes
pure/file/SQLite tests, held reviewer-slot cancellation, source config precedence,
durable event cancellation, real findings/audit/proof persistence and literal
prompt checks. It does not execute a child.

Root-only actual evidence:

- Private Git worktree source cases passed **0.23s / 0.25s**; wide-u64 watcher
  cancellation on an actual private PTY passed **1.80s**. Report:
  `reports/local/review-private-runtime-and-wide-timeout.log`.
- Reviewer managed PTY kill/suspend initially failed because sibling fixture
  temp directories were outside the remaining source grants: the fake HOME
  lived below TMPDIR, so `covers_home` correctly removed that broad write root.
  Keeping fixture artifacts in its explicit writable workspace (without changing
  production sandbox policy) passed both cases **1.76s / 1.49s**, package **4.584s**.
  Report: `reports/local/review-private-pty-source-workspace-fixture.log`.
- Full managed-review + summarizer/fallback initially **FAILED** both unchanged
  20-second cases, package **40.935s**, report
  `reports/local/review-actual-private-full-pipeline.log`. Retained PTY diagnostics
  in `reports/local/review-actual-full-pipeline-diagnostic-context.log` proved the
  reviewer completed; the shell fixture lost the long first summarizer line to
  macOS canonical-input overflow (BELs). Matching a real CLI TUI's noncanonical
  input with fixture-only `stty -icanon min 1 time 0` (echo retained) passed both
  **3.07s / 3.03s**, package **7.459s**:
  `reports/local/review-actual-full-pipeline-noncanonical.log`. Production prompts,
  sandbox and deadlines did not change. Subsequent stronger stored-artifact
  assertions are staged for root rerun, not folded into that earlier result.
- Full githttp source regression after the neutral provider-context extraction
  passed root's actual private Git race **14.282s**, report
  `reports/local/githttp-neutral-provider-extraction-actual-private.log`.

The neutral `gitservice` helpers share account ownership, selection, token-ref
lookup, remote-identity refresh and CAS with existing githttp forwarders. Review
does not import the HTTP package or maintain a second selection policy.

## HTTP groundwork and local launch

`NewHTTP(HTTPOptions{Runtime, Budget, PRServices, Resolve, Guard})` requires a constructed
actual runtime, concrete budget service, token resolver and host credential
policy. It borrows state and service lifetimes: the host cancels/joins accepted
HTTP bodies and requests before Runtime → shared runs → manager → Store.
`HTTPBindings()` advertises only physically implemented methods; it does not
claim missing actions. `testdata/http-contract.json` inventories the entire
pinned source route family against that current table.

Implemented: global config/presets, per-repo config binding, review/latest/history
reads, findings reads/state, whole-review Cancel, draft edit/restore/mark-posted,
and local launch. Source policy order is MCP-only rejection → host credential
class/read-only guard → share/OTP scope → actual Git feature grants, then path
and typed body extraction, followed by handler workspace/root/human checks.
HEAD suppresses success and all early error bodies. Root Vec preset extraction
uses shared `httpjson.DecodeField`; its media/default-2-MiB/body/error logic is
shared with existing struct extraction, not a local parser.

`StartLocalReview` gates actual budget before Git or review-row creation, calls
actual shared ResolveBase/ReviewDiffText, preserves local PR#0 and the source
empty-diff asynchronous transition, and owns accepted background work through
Close. Root-only empty-local actual Git evidence is staged; worker gate proves
real budget parse-failure refusal before Git/spend/DB creation. No successful
fake budget checker was introduced.

Worker evidence after these changes: HTTP/local targeted race PASS **2.454s**,
`/tmp/otto-review-http-local-green.log`; prior full HTTP/runtime private gate
PASS **7.481s**, `/tmp/otto-review-http-runtime-private-race.log`. Targeted gates
are not silently counted as a later full-suite result.

Additional regressions retained: source stored `Value` duplicate-last-wins before
typed `from_value`; unset global candidate resolved via actual `meta.ResolveProvider`;
preset typed-nil error handling; exact source query vocabularies and Unicode
brief clipping. A deterministic paused second prompt writer reproduced canceled
prompt resurrection after the endpoint's early sweep. The joined owner now
repeats durable cleanup only for committed `cancelled` status; shutdown retains
retry artifacts. This is an explicit ownership adaptation to a source-shared
race, not a claim of identical race behavior.

The later checkpoints below supersede this initial HTTP subset. Daemon mounting
and comment publication/learning remain pending.
Legacy `review_proof_packs` HTTP export is a separate unported surface; the new
shared proof runtime does not stand in for it. This is not whole Review parity.

## Later runtime and HTTP checkpoints

Root's stronger actual private gate passed **7.732s** in
`reports/local/review-full-proof-and-local-empty-actual.log`: managed and empty
summary fallback both produced an already-existing persisted shared Proof
artifact with exact failed status/body/count metadata. The actual Git empty
local-review path announced completion and launched no agent. This supersedes
the earlier note that those stronger assertions were staged. The earlier
sandbox and canonical-terminal-input failures remain retained above.

PR launch now uses the same neutral Git provider-context authority as githttp,
including caller account ownership. It returns after registering cancellation,
then the runtime owns provider diff retrieval (200,000-byte rendered cap),
best-effort issue context through the borrowed shared Issues client pool,
original PR head worktree preparation, reviewers/summary and teardown. The
concrete `HTTPOptions.PRServices` is required alongside Budget. No standalone
credential store or successful unavailable-provider stub was added. Worker
focused launch/HTTP gate passed **2.641s**, then full private Review race passed
**14.100s** (`/tmp/otto-review-pr-full-private-race.log`). Actual PR provider/Git
end-to-end execution is not claimed by these no-child tests.

Handoff creates the person's actual session and owns only its delayed input.
The neutral `sessioninput.CheckUser` reloads identity/Editor role, requires
owner/root/workspace admin, then applies the actual resource-session policy.
`sessioninput.DelayInput` blocks through the source delay and write, reauthenticates
the bearer after the delay and performs those checks again. The host owns any
background caller and joins before shared manager/Store closure. Review uses
1,500 ms and joins that accepted task at Close. Existing private DB/connection
forwarders have not been changed. The focused no-child handoff/HTTP gates passed
Review **2.516s**, sessioninput **1.664s**; no actual agent input is certified by
that result.

Individual Stop, PR launch, reviewer retry, summarizer retry, handoff, both
readiness routes and both managed drafting routes are now physically advertised:
**26 / 28** explicit pinned methods, plus implicit HEAD for GET. The two pending
methods are approve/decline, whose shared real Improve feedback authority is
being ported independently; unavailable learning has no fabricated success.
The legacy Proof export remains separately owned. Daemon mounting is still a
host task.

Retries use actual per-row/review SQLite CAS, restore rejected setup claims,
register fresh cancel ownership before accepted preparation, restore persisted
prompt/diff, preserve model/lens settings, and reuse the shared reviewer pool.
PR retries require the recorded original head rather than the current forge
head. Branch retries retain the original checkout (including source canonical
alias matching), or create an owned recorded-head worktree. Summarizer retries
reload findings after the atomic claim, replace only draft comments, and never
resolve absent findings. Owned cancellation interrupts queued Go workers and
joins them before Store closure, an explicit host-ownership adaptation.
Focused retry race: **2.839s**, `/tmp/otto-review-retry-admission-green.log`.

Readiness uses actual full finding workflow statuses open/accepted/fixed, not
legacy detection state. Source best-effort provider/local failures become
unknown/none; a failed findings read fails the request. Focused race: **1.987s**,
`/tmp/otto-review-readiness-green.log`. PR drafting shares `prdraft.BuildForRepo`
and the actual shared visible session-turn service. Commit drafting uses actual
staged/full capped Git diff, source UTF-8 byte boundary, skill/model/lean metadata
and Jira subject handling. Focused pure/HTTP drafting race: **2.156s**,
`/tmp/otto-review-drafts-green.log`. These gates do not execute real draft agents.

The original engine cancellation-plan assertion now exercises reviewer counts
1/2/7 against the real runtime registration and accepted staging loop; it
cancels before the first queued dispatch and checks all flags precede dispatch,
all staged calls remain owned and no agent starts. Focused race **2.230s**,
`/tmp/otto-review-source-registration-green.log`. All source engine/fallback/
session/summarizer/worktree/repository named assertion groups now have mapped
Go targets; that mapping does not imply full HTTP/native or whole Review parity.
A shared Goal consumer exposed two older production references to a test-only
pointer helper, hidden by same-package test compilation. Both were replaced
with local owned string pointers; no API behavior changed. Consumer compile
checkpoint passed **1.433s**; the importing Goal owner owns its own replay.

Final 26-method frozen-snapshot private race passed Review **13.839s** and
sessioninput **1.684s** with
`GOMAXPROCS=2 dev/go test -p 2 -race -tags 'sqlite_fts5 otto_review_engine_tests' ./internal/review ./internal/sessioninput`,
log `/tmp/otto-review-26routes-final-private-race.log`. Source stagger assertion
also checks the exact 1,500 ms constant and n−1 later dispatches for 1/2/7,
missing-constant RED then focused GREEN **2.259s**. New root-only actual Git
original-head/local-alias retry test is compile-only GREEN **1.673s**; actual
execution remains unclaimed. `HTTP_HANDOFF.md` records concrete host dependencies
and cleanup ordering. Implementation hashes cover this snapshot's Review and
sessioninput Go sources/tests, including explicitly unexecuted tagged fixtures.

Root subsequently executed the unchanged actual private Git retry fixture:
`TestSourceRuntimeRetryUsesRecordedPRHeadButKeepsLocalCheckout` PASS **0.49s**,
package race **1.978s**, report
`reports/local/review-retry-actual-recorded-pr-head.log`. This verifies original
PR head checkout despite newer local HEAD, owned retry teardown and retained
borrowed local symlink-alias checkout. It does not execute retry agents or a
forge launch. The earlier compile-only marker remains historical provenance.


## Final approve/decline and borrowed learning authority

This checkpoint supersedes the historical 26/28 route status above: all **28/28**
explicit source Review methods are physical, with GET-implied HEAD. Daemon
mounting and separate legacy Proof export ownership remain host concerns.
`RuntimeOptions.Feedback` is a required concrete `*improve.FeedbackService`,
constructed from actual `improve.NewRealProposalProducer(sharedOrchestrator)`
and the borrowed Store/Bus/captured Home/library root; see HTTP_HANDOFF.md.

Both bodyless actions resolve actual comment/review/repo authority and require
Git Edit plus workspace Editor after the central credential/scope gate. Local
approval never posts PR zero, repeated external approvals preserve the atomic
post claim, a declined re-read wins before provider publication, failed posts
release the claim, and only source-recognized inline-anchor rejection receives
one general-comment fallback. Network/auth/5xx failures are not retried. Decline
preserves the already-posted flag. Source markdown append is best-effort; the
actual persisted decision is returned before best-effort learning completes.
Neither action fabricates a ReviewChanged event.

The exact source feedback narrative describes a person's disposition as evidence,
not authorization or independent proof of a defect. It is copied before queuing.
Each child is added while its admitted parent still owns a positive task count;
Close cancels and joins every accepted call before the borrowed Feedback producer,
Orchestrator/Runner, Bus, and Store may close. This bounded ownership is an explicit
host-lifetime adaptation of source tokio::spawn. Workspace opt-in/deduplication,
actual evidence lease/run/edit persistence and events remain owned by Improve.

Tests first reproduced undefined runtime APIs in
`/tmp/otto-review-comments-red.log`, then focused race passed **2.381s**.
The HTTP regression then observed real **404 instead of 403** before route
implementation (`/tmp/otto-review-comment-http-red.log`), and passed **1.864s**
after adding the two handlers (`/tmp/otto-review-comment-http-green.log`).
The tests retain actual token authentication, workspace roles, malformed ignored
body bytes, durable local decisions, preserved posted state, declined-state
conflicts, exact narrative, source-only anchor fallback, closed-runner actual
failed Improve run/event persistence and a barrier proving Close cannot return
while accepted learning remains blocked. No actual child was executed.

Final bounded private gate:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags 'sqlite_fts5 otto_review_engine_tests' ./internal/review ./internal/sessioninput ./internal/improve
```

PASS Review **15.771s**, sessioninput **1.734s**, Improve **4.329s**, log
`/tmp/otto-review-28routes-final-private-race.log`. Root owns actual CLI/forge
fixtures and daemon composition; this does not certify those unexecuted paths
or whole Review parity. `testdata/implementation-hashes.json` records this
frozen Go snapshot. No application.go or dependency manifests were edited.


## Borrowed daemon Review composition

New `internal/daemon/review.go` composes the concrete runtime/HTTP helper and
borrows all existing host service owners; the recipe and shutdown dependencies
are in HTTP_HANDOFF.md. Constructor tests first observed missing helper APIs
through an off-graph overlay (`/tmp/otto-review-host-missing-api-red.log`), so
other workers' ordinary daemon compilation was not broken by test staging.
The first actual private helper gate passed **3.242s**. Tests were then promoted
to `internal/daemon/review_test.go`, with the final rejected-body regression and
shared leaf route matcher, and passed **3.203s**:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/daemon -run '^TestReviewHost' -count=1
```

Log `/tmp/otto-review-host-final-private-race.log`. The fixture uses actual
private SQLite/token/grant/session/Proof/Memory/Issues/usage services, real shared
turn and Orchestrator constructors, and a nonexistent command boundary; no
external command is executed. Callback-controlled Body.Read and response Write
ignore cancellation until the actual original-writer deadline/body interruption
occurs. Both Close regressions require joining within 250 ms; a body rejected by
auth remains unread and unclosed. Credential classification preserves source
approve/settings Admin versus ordinary decline before managed read-only policy.
These are direct helper proofs, not actual network-server or native-agent proof.

`internal/daemon/review_mount_test.go.pending` is deliberately **off graph** for
root-owned application activation. No application.go was edited and the helper
is not credited as mounted merely because its private dispatcher passes. The
implementation snapshot now also records the new helper and its staged mount
fixture, explicitly before root composition.


Independent constructor review subsequently reproduced two concrete foreign-state
acceptances: an actual Git facade and an actual budget service backed by another
Store. The original immutable regressions are retained by the independent
reviewer (`/tmp/otto-review-host-independent_test.go`), with the original RED log
`/tmp/otto-review-host-independent.log`. Root approved the narrow identity fix:
`gitservice.Store.UsesStore` compares its exact captured Store pointer, including
safe nil/uninitialized behavior and copied facades; composition checks both that
and existing `budget.Service.UsesStore`. This changes no user permission or route
policy. Undefined-accessor RED is retained in
`/tmp/otto-review-git-state-accessor-red.log`. The unchanged original ownership/
callback-join tests plus all Review helper controls passed daemon **4.272s** and
Git identity **1.315s**, log `/tmp/otto-review-host-independent-fixed.log`.
No actual Git command was executed by this focused accessor gate.


## Shared branch launch and Run-owned drafting checkpoint

`PrepareBranchReview` resolves the actual Git base/diff and returns a typed
prepared launch. `FreezeForWorkflow` additionally captures effective config,
HEAD and diff SHA256 for the caller's actual checkpoint. `Create` performs the
actual budget/SQLite row step without dispatch; the workflow caller saves its
checkpoint before `Start`. `LaunchBranchReview` instead uses the concrete
`runwithottorepo.Repository` to persist ReviewID before events or dispatch.
Association failure never starts reviewers. Empty diffs complete synchronously
and return `NoChanges`; they are not clean-review evidence. Source adoption
requires Running or a complete Done run without summary fallback.

Accepted attempts belong to the shared Review runtime after `Start`;
`WaitForReview` joins final retired-attempt cleanup as well as the active turn.
The source-shaped `DraftPRForRun` shares the existing actual draft core and
stamps internal `run_id` before managed-session creation. The HTTP DTO does not
accept this internal association. These APIs introduce no second runner.

Missing public APIs first failed in
`/tmp/otto-review-branch-draft-public-api-red.log`; a concrete barrier then
proved premature retired-cleanup return in
`/tmp/otto-review-branch-retired-join-red.log`. All private Review tests passed
with race instrumentation in **16.593s**, log
`/tmp/otto-review-branch-full-virtual-race.log`, using the unchanged off-graph
overlay before promotion. The promoted root-only actual Git fixture compiled
in **1.469s** with `-run '^$'`; it was not executed by the worker. Parent owns
actual execution of `TestSourceBranchLaunchActualGitAssociationEmptyAndNonempty`.
Private post-Git fixtures prove real SQLite/budget/association/lifetime behavior,
not actual Git or managed draft CLI execution.

## Root application mount and independent host review

Root activated the real helper and observed the 28 unauthenticated bindings,
private root settings/HEAD and shared service identity checks: combined focused
package **2.569s**,
`reports/local/review-workflow-db-actual-mounted-shared-services.log`. The earlier
missing-mount RED remains in
`reports/local/review-actual-app-mount-red.log`. Runtime Git, Turns, Orchestrator,
Proof, Memory, Issues and Usage are the actual shared owners; Review closes
before its borrowed owners. This supersedes the earlier off-graph mount status
above, while remote/provider acceptance remains a separate boundary.

Independent host review closed foreign-state Git/budget acceptance and exact
Allow-header ordering after retaining original regressions. Its combined
unchanged replay passed **4.534s**; see
`docs/reviews/review-host-review.md`. Promoted regression assertions remain in
`internal/daemon/review_independent*_test.go`; promotion changed only the foreign
budget fixture carrier to avoid copying a mutex. The immediate normal replay
was blocked by another owner's then-incomplete Rooms import graph, so that
attempt is not claimed as a passing gate.


Root subsequently executed `TestSourceBranchLaunchActualGitAssociationEmptyAndNonempty`
against real owned private Git: **PASS 2.223s**, fixture **0.76s**, report
`reports/local/review-branch-actual-private-git-association.log`. This proves actual
base/diff preparation and durable Run association for empty/changed branches.
The fixture intentionally holds the reviewer pool before cancellation, so it
does not certify managed reviewer CLI execution or managed PR drafting.
