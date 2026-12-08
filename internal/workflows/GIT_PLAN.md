# Git PR workflow node checkpoint

Source: `otto-server/src/workflow_engine/nodes/git_pr.rs` and its
`git_pr_tests.rs`, shared `workflow_engine.rs` repository resolution/provisioning,
`run/admission.rs::isolate_repos`, and `run/finalize.rs` cleanup. The immutable
workflows source inventory remains authoritative for the full assertion count.
This checkpoint does not mark that inventory complete.

## Concrete host

`ServiceOptions.Git *WorkflowGitHost` borrows the actual `gitservice.Store`,
trusted `gitservice.Options`, same-store `ProviderContextOptions` and optional
actual `PRProofHost`. Agent-backed drafting requires the already shared real
AgentHost and default-provider resolver. Missing host reports unavailable;
incomplete configured hosts fail construction. Each LocalGit is bound to the
owned workflow context and closed within the node, so caller disconnects do not
own writes and workflow cancellation still cancels them.

The node resolves ordered targets, deduplicates by actual registered repository
ID, retains per-repository errors, builds the shared actual Git diff/skill prompt,
runs the existing managed turn with no result-file requirement, parses the shared
PR draft format and Jira title rule, and optionally pushes/creates through the
same neutral PR create core as Git HTTP. Dry runs do not push. Failed push still
attempts source PR creation. An open request with no successful PR and an open
error fails instead of reporting success. Output preserves first-PR compatibility,
all resolved repo IDs, notes, counts and all per-repo PR entries.

## Explicit source ordering corrections

Coordinator-approved safety corrections are intentional:

1. The original leftover commit checks textual `wt != repo.path`. The port
   requires canonical inequality, a matching Git common directory and an exact
   linked-worktree top level before sweeping leftovers. A symlink or descendant
   of the user's main checkout cannot authorize a commit.
2. The original push reads a bound account token before the later provider
   context authorizes that account. The port applies the exact existing
   `auth.AuthorizeOwner` rule before token reads or push. Denial is retained as
   the repository's open error and still participates in `require_opened`.

3. Cleanup requires checked Git removal and absence of the directory, then
   removes only an empty run directory. Failed removal or unknown content stays.
4. A remote tracking ref must contain the complete local run branch before
   deletion. Mere tracking-ref existence cannot prove later local commits were
   pushed. Merged branches retain the source merged-into-HEAD rule.

These corrections add no workspace visibility or filesystem root rule.

## Verification and remaining gate

Observed RED: absent WorkflowGitHost, ServiceOptions.Git, path matcher and hooks
probe APIs. Focused policy/pure race then passed: workflows 1.906s and prdraft
1.283s. The ownership fixture uses an actual private SQLite account and proves
that foreign ownership is rejected before secret access. This is not yet proof
that the whole publication sequence avoids push; that actual remote fixture is
still required.

Root-only native fixtures staged under `OTTO_WORKFLOW_GIT_NATIVE=1` and
`OTTO_WORKFLOW_AGENT_NATIVE=1`: main checkout and symlink preserve HEAD/work;
dedicated linked-worktree leftovers commit exactly once before a real unknown
provider failure; actual test-binary PTY transcript draft retains Jira title,
PR output and session teardown. No installed CLI or user repository is used.
The coordinator captured this first actual gate: workflows 4.837s and gitservice
1.367s, in `reports/local/workflow-git-pr-actual-private-first-gate.log`. The actual
bare-remote/forge publication and foreign-owner cases remain separately staged.

The host binding gate requires actual private bare remote/forge publication,
ownership, declaration resolution, isolation, cleanup and session retention. Driver admission now uses source normalized entries and provisions clean base
worktrees before executing nodes; derived input is cloned into owned runtime
facts without overwriting persisted WorkflowRun.Input. Failed isolation preserves
prior history or skips fresh nodes. The actual driver RED (existing repos refusal)
is retained in `reports/local/workflow-git-admission-actual-driver-red.log`.
The new driver/cleanup implementation's focused private policy race passed
(workflows 2.093s; production consumer workflowhttp 1.512s, no selected HTTP
behavior tests). Native admission and cleanup are staged for coordinator execution.
Cleanup is serialized and bounded to 30s inside each owned driver; Close cancels
and joins it. Reopen retention uses live session states and the source 24h window.
This is not an implemented automatic startup sweep. Automatic
startup adoption/sweep is a separate coordinator gate. Other unsupported node
families remain explicit errors.


The expanded coordinator gate retained an overall FAIL (workflows 11.732s;
`reports/local/workflow-git-pr-admission-cleanup-actual.log`). Admission,
normalization, original request preservation, cleanup (including stale origin,
failed removal and unreadable content), session reopen retention/expiry, original
Git safety/draft cases and foreign-owner-before-push all passed. The own-account
publication peer decoded GitHub provider wire into the internal Otto DTO, so its
field assertion failed. Source `otto-git/src/providers/github.rs:559` constructs
exactly `title`, `body`, `head`, `base`; proof metadata is not a forge payload.
The corrected fixture checks exactly those four fields and now also requires the
final output URL. This is a fixture correction with no production change;
publication and the whole expanded packet await the coordinator rerun.


The corrected actual publication fixture then passed (workflows 5.603s;
`reports/local/workflow-git-pr-publication-actual-correct-forge-wire.log`), including
source GitHub fields, output URL, bare push and foreign-owner denial before all
credential/push/forge effects. New neutral `githttp.ProviderBinding` borrows the
actual store/policy/credentials/provider/proof pointer and clones command options.
`daemon.borrowWorkflowGit` forwards those dependencies; the app owner mounted
ExecutionGit and closes workflows before the borrowed Git handler. A nil Proof
hook is represented honestly until its separate real adapter is composed.

The first actual mounted Git graph verified declaration provisioning/start and
then failed because the test provider shim rejected daemon-appended context CLI
flags before printing readiness (`reports/local/workflow-git-actual-mounted-agent-forge.log`).
The fixture now accepts its positional prefix plus real provider flags and
requires the observed context-file flag. Production readiness, retries and
wire deadlines are unchanged. The mounted rerun remains pending; there was no
missing-host RED because the coordinator mounted the host before this test ran.

Latest mounted actual private workflow gate passed in 26.457s (test 24.11s),
`reports/local/workflow-git-actual-mounted-source-bounded.log`. Its whole-graph
fixture bound now includes source IdleConfirm20s plus the two existing Claude
SubmitConfirmFor(1) stages; production timeouts and publication/main-WIP/session
assertions were unchanged. This closes the prior 20s fixture-bound failure.
