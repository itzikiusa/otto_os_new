# Review host handoff (28-method checkpoint)

The source is pinned revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`.
`testdata/http-contract.json` is the complete 28-explicit-method route inventory;
`HTTPBindings()` advertises all 28 physical methods. Approve/decline borrow
the actual independently ported Improve feedback authority. Legacy Review
Proof exports are separately owned and are not these shared Proof operations.

## Actual dependencies

Construct `NewRuntime(lifetime, RuntimeOptions{Reviews, Users, Workspaces,
GitStore, Manager, Runs, Registry, Resolver, Library, Trust, Settings, Events,
Findings, FindingEvents, Proof, Feedback, Home, TempDir, GitOptions})` with the same concrete
instances used by the daemon. `Pool == nil` selects the process-wide source
reviewer pool. Captured Home/temp/Git environment must describe the daemon's
actual host context; no discovery or command runs at import/construction.

Construct the borrowed feedback authority with the existing shared
`*orchestrator.Orchestrator`:

```go
producer, err := improve.NewRealProposalProducer(sharedOrchestrator)
// Handle err before continuing.
feedback, err := improve.NewFeedbackService(improve.FeedbackOptions{
    Store: store, Events: eventBus, Home: capturedHome,
    LibraryRoot: actualLibraryRoot, Producer: producer,
})
// Handle err; pass feedback as RuntimeOptions.Feedback.
```

This concrete service checks the source workspace opt-in and deduplicates actual
comment/disposition evidence. It has no Close and owns no background workers;
Review owns every queued call. There is no successful no-op learning adapter.

`NewHTTP(HTTPOptions{Runtime, Budget, PRServices, Resolve, Guard})` requires:

- actual `*budget.Service`;
- `PRServices{Secrets: gitservice.SecretReader, Issues: *issues.Repository,
  Clients: *issues.ClientPool}` borrowing the same secret authority and issue
  client pool as the host; `ProviderFactory` is optional and defaults to the
  real shared Git provider implementation;
- actual token `Resolve(*http.Request)(auth.Context,error)`;
- source central credential/read-only `Guard(*http.Request,auth.Context,pattern)`.

The leaf applies MCP-only denial before the host Guard, then share/OTP denial,
then actual Git View/Edit grant. Handler path/typed body extraction precedes
workspace/root/human checks in source order. Guard must implement the source
route credential classification and read-only policy, not duplicate later Git
feature grants. HEAD must be mounted along with every GET; leaf body suppression
already covers early authentication/extraction/authorization errors.

Forward the original request URL/EscapedPath to the leaf; it decodes each route
segment once, including encoded IDs. Public `HTTPBindings()` patterns use source
`{name}` placeholders and `/api/v1` prefix. No daemon changes are in this package.

## Lifetime and execution

The host owns accepted HTTP-body interruption/admission and joins HTTP before
closing Runtime. Runtime.Close fences new work, cancels its lifetime and joins
accepted PR/local runners, retries, handoff delay, draft calls and queued
approve/decline feedback. The immutable source feedback narrative is captured
before queuing; request cancellation does not cancel that accepted child task.
Runtime shutdown cancels and joins it. Keep the feedback producer and its actual
Orchestrator/Runner alive through this join. A Close timeout
is not completion; later calls share the same join. Keep borrowed repositories,
secret authority, Issues pool and Git/provider infrastructure alive until that
join. Then close/join shared Runs before Manager and Store. Shared Runs retains
ownership of its own accepted startup even where its existing source absolute
turn deadline has returned; Review does not replace that shared policy.

Handoff leaves the real created session with its person owner and owns only the
source 1,500 ms delayed, reauthenticated input. It must not retire that normal
session when the Review HTTP request ends. Reviewer retry uses the persisted
original revision, and summary-only retry never resolves absent findings.

## Evidence boundaries

`otto_review_engine_tests` enables the private SQLite/no-child runtime and HTTP
suite. `otto_review_runtime` additionally enables root-executed actual private
Git/PTY tests. Do not count compile-only tagged checks as actual execution.
Existing actual managed/fallback Proof and empty local-Git root gate is retained
in `reports/local/review-full-proof-and-local-empty-actual.log` (7.732s).

Root executed `TestSourceRuntimeRetryUsesRecordedPRHeadButKeepsLocalCheckout`:
PASS0.49s, package-race1.978s, report
`reports/local/review-retry-actual-recorded-pr-head.log`. This certifies that
private original-head/local-alias retry Git path only. Actual PR remote-provider launch, retry agents, handoff input and managed
PR/commit drafting still need their own root private fixtures. Pure boundary
and source assertion tests do not establish that end-to-end coverage. No live
repositories, user profiles, commercial CLIs or public forge calls were used.


Final private 28-method gate passed Review **15.771s**, sessioninput **1.734s**
and Improve **4.329s** with the bounded race command in PARITY.md. The new
learning fixtures use actual SQLite/services and a concrete disabled opt-in or
an explicitly closed real runner. The latter proves actual failed-run/event
persistence without launching a CLI. Inline-anchor retry assertions use a
private provider boundary fixture; they are not real forge connectivity proof.
Approve/decline are bodyless, enforce actual Git grants/workspace Editor and
preserve existing publication state. They do not emit a fabricated ReviewChanged
notification; actual Improve service events are retained.


## Concrete daemon helper (not application wiring)

`internal/daemon/review.go` now supplies `composeReview(parent, store, tokens,
policy, manager, providers, bus, reviewHostOptions)` and `dispatchReview(next,
owner)`. Supply captured `Home`, the existing context `Library`, actual `Git`
store facade and `GitOptions`, plus the existing `Database`, `Proof`, `Issues`,
`Usage` owners and `Secrets`. `TempDir` may be supplied explicitly; absence uses
the source neutral process temp directory. The helper refuses validation-only
profiles and incomplete dependencies before activation.

The helper borrows `Database.assistant.turns` and
`Database.orchestrator.orchestrator`, constructs the concrete Improve producer
and feedback authority against those shared services, and borrows the actual
Proof service with its live same-state Memory owner, Issues repository/client
pool and live usage budgets. It creates no second runner, turn service, Memory,
Proof, usage engine or secret authority. Source repo/resolver facades share the
borrowed Store and registry.

Mount the dispatcher only after all those dependencies exist. Add its `Close()`
to both successful shutdown and later-composition-error cleanup, ahead of all
borrowed owners. It fences new requests, cancels accepted handlers, interrupts
request reads and response writes through the **original** ResponseController,
closes accepted bodies and joins that callback, then joins the Review runtime.
The helper does not close any borrowed dependency. Rejected-body reads and closes
remain untouched on ordinary authentication/authorization failure.

The host guard preserves source Admin classification for settings/pr-review
writes (including presets) and comment approve. Decline is ordinary: source
`is_gate_decision` does not include that suffix. MCP-only, class, managed
read-only, scoped credential, Git grant and handler workspace checks retain the
source order. No successful generic authorization callback is installed.

The actual application mount test is staged off graph at
`internal/daemon/review_mount_test.go.pending`. Coordinator must activate it and
observe mounted source28 behavior; the helper gate does not certify app wiring.
Scoped private helper race passed **3.203s**, including exact28 unauthenticated
route templates, real local decisions, credential/read-only precedence,
250 ms blocked body/response shutdown bounds, rejected-body preservation and
incomplete-authority refusal. No PTY, CLI, Git command or forge was executed.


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
