# Actual Review node checkpoint

The source node is `otto-server/src/workflow_engine/nodes/review_run.rs`;
launch/adoption is `otto-server/src/review_launch.rs`. All11 original pure gate cases/assertions now have retained source-focused Go
subtests; source config/context plan tests also pass in1.722s under race.
Actual coordinator launch/adoption fixture passed2.229s (.52fixture), report
`reports/local/workflow-review-actual-prepare-adoption.log`: real Git/DAO/Prepare/
Create/checkpoint/Start, same request adoption and changed request new row. Empty
diff intentionally started no reviewer agents. The166-vector
byte-copied Rust oracle packet is staged for coordinator capture; it is not yet
counted as passing. These helpers do not register review_run as implemented.

The real adapter will borrow the existing Review Runtime and its same Repository,
event bus and actual budget.Service; no second reviewer executor or callback.
Frozen PrepareBranchReview(FreezeForWorkflow=true) yields effective config, HEAD,
resolved base and diff hash. Workflow owns its original request checkpoint:
compare frozen input for adoptable Review, otherwise Create actual Review,
save durable child association BEFORE Start, and emit actual association failure
if that save fails. Adoption consumes no new review budget. After accepted Start,
await=false transfers work to the Review runtime; awaited cancellation must cancel
and join the real child. Review status/agent reads and event wakes must avoid
loading all comments on every wait. Source timeout defaults5h/floors60s, waits
recheck5s, and source active workflow budget still applies.

Target priority is explicit node target, published input repos[], single worktree,
live run registry, then source registered-repo run context resolution. Live registry
base overrides stale published input base. All-declared-error must fail rather than
falling back to the user's current checkout. Mode uses original run override before
node mode before actual stored review config. Required checks are delegated to an
actual reviewer; the daemon never executes graph command strings as shell jobs.
Goals grading uses the actual shared managed AgentHost and configured summarizer
provider (or reviewer/default), with source failure notes, never fabricated grades.

The registered driver's unchanged emptydiff actual gate passed2.533s (.82fixture)
in `reports/local/workflow-review-actual-driver-green.log`, after unsupported
behavioral RED1.249s. Both reporting and require_pass paths retain real output;
empty diffs never receive a clean passing score. Source config/context and target
resolution use actual repositories and shared Review helpers. A registry-ID match
with no base preserves input base; an unrelated worktree match cannot override it
(behavioral RED0.476s, focused race GREEN1.929s).

The coordinator's corrected combined actual run passed the real managed finding/
summary pipeline (3.21s fixture), active-budget cancellation/join (.40s), explicit
Cancel/Close (.79s), adoption (.50s), and emptydiff modes (.71s). The 6.690s package
run still failed one new normal-transfer fixture expectation: empty pending agents
have source vacuous coverage=true, while status remains running and passed=false.
The corrected fixture retains actual child ownership, status, score and reason
assertions and awaits the coordinator rerun. Report:
`reports/local/workflow-review-actual-all-source-corrected.log`. Source
`otto-state/src/reviews.rs:54` derives `any(fallback).then_some(true)`, so a genuine
managed summary strictly has None rather than Some(false).

The active-budget test first reproduced a real defect: run context remained alive
while the active-budget context expired. Source `run/finalize.rs` stops children
before terminal writes/events. That path and idempotent early-exit cleanup now
pass the actual child test. Owned cleanup calls actual Cancel then WaitForReview
synchronously, preserving trusted context without canceled node deadlines; no
detached cleanup goroutine is used. Normal completion transfers child ownership.

Pending: final normal-transfer rerun, managed goals agent fixture, daemon same-host
borrowing and mounted execution. Source progress-post/result delivery and full
workflow/Review/UI/resource assertion certification are not implied by this node's
focused evidence.

The corrected all-source actual fixture gate now passes8.298s with no filter
exclusion: `reports/local/workflow-review-actual-all-source-final.log`. This
includes normal fire-and-forget transfer as well as all cases above. The actual
application missing-binding RED1.398s became shared closed-runtime GREEN2.364s
(`reports/local/workflow-review-actual-app-shared-binding-green.log`): the mounted
node borrows the real same Review runtime and refuses before Git/provider work,
with zero children and no repository writes. Managed goals and mounted actual
managed Review execution remain separate pending obligations.

Actual managed Goals fixture now passed 26.970s under the coordinator's private
Git/PTY lane (workflow-review-actual-private-goals-provider-model.log). The three
real managed reviewer, summarizer and Goals turns verify review80 + goals100 →
90, complete coverage/require_pass, actual associations and source provider/model
selection. The unchanged combined fixture is promoted with both native opt-in
guards; ordinary tests do not launch it. Prior failed fixture/handshake receipts
remain retained. Source rich chat progress, exact Rust166 vectors, full mounted
managed Review and complete assertion/UI/resource coverage remain pending.
