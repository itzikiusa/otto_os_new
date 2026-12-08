# Eval scoring service

Authority: pinned `crates/otto-server/src/eval_score.rs` plus the existing
`internal/skillscore` port of `crates/otto-core/src/eval_score.rs`. The server
file has **three named source tests**, not fourteen. The family inventory's
fourteen groups combines these three with eleven original pure core groups;
that count does not certify the service or replace its assertion mapping.

`New(Options{Store,Evals,Proof,Git,Events,GitOptions})` requires actual selected
state and shared event authority. It creates no worker or process. These are
borrowed services; the Eval owner must cancel and join its workers before their
lifetimes end. `ScoreIteration` joins its own 20ms atomic-cancellation observer
and actual local Git/command ownership before returning. There is no alternate
runner callback or successful simulated evidence.

Public methods mirror source `score_iteration`, `rescore_with_human`,
`rescore_validation`, and `publish_validation_retry`. `ScoreIteration` accepts
the shared typed eval, iteration, golden pointer (source deliberately unused),
weights, optional diff-base/test/lint strings, and atomic cancellation flag.
`UpdateGuard(ctx,id)` is a process-wide shared keyed lock; release is idempotent
and unused entries are removed. The host must use it for rating and retry
admission. `RescoreWithHuman` and `RescoreValidation` do not acquire it again;
`PublishValidationRetry` and final initial-score publication acquire it
internally. No lock is held while an agent or verification command runs.

Scoring uses real Proof `Task` packs and source lexical longest-prefix registered
repo linking (no canonicalization). Diff collection remains best effort; command,
review, approval and recompute errors are retained. The first diff artifact alone
supplies diff-risk. Validators are incomplete unless every status is exactly
`done`; failures replace stale passing review artifacts. Latest persisted human
ratings are re-read after commands and during retry publication. Retry badges
retain the full validator denominator, counting incomplete agents as zero.
An existing explicit zero-weight score remains zero-weight. Missing prior scores
use shared source defaults. Review findings reuse `skillevalcore.ScoreFindings`;
math reuses `skillscore`, without a second scoring implementation or JSON parser.

## Source assertions

- `validation_retry_keeps_the_latest_persisted_human_rating` →
  `TestSourceValidationRetryKeepsLatestPersistedHumanRating`: the original four
  stored-rating/score-rating/note/composite assertions; an additional real
  Approval repair assertion covers the source retry recovery comment.
- `errored_or_failed_retry_replaces_previously_passed_review_evidence` →
  `TestSourceErroredFailedRetryReplacesPassedReviewEvidence`: initial 100 review
  control, then both original error and failed-finding cases retain all three
  score/artifact/status predicates.
- `cancelled_scoring_kills_command_and_never_starts_lint` → root-only staged
  `TestSourceCanceledScoringKillsCommandAndNeverStartsLint`, build tag
  `skillevalscore_runtime`, opt-in `OTTO_SKILL_SCORE_TEST_PROCESS=1`. It retains
  source started-file/10s wait, returned error, 1200ms settling, no late file and
  no lint file. Actual execution remains pending until the coordinator runs it.
- Eleven core groups remain in `../skillscore/source-provenance.json`; their
  implementation and original assertion bodies were not edited here.

Additional private tests cover missing worktree, cancellation before side
effects, selected Store/Proof/Git/event identity, zero-weight ratings, foreign
Proof pack refusal, retry denominator and status/headline publication, source
rune title truncation and u64-to-u32 wrapping, and lock cleanup/cancelled waiters.

## Evidence and execution boundaries

Missing-API RED: `/tmp/otto-skill-score-red.log`. First seven private groups:
GREEN package 2.709s. Physical corrected suite with the root-only body explicitly
SKIPPED: `/tmp/otto-skill-score-physical-corrected.log`, scorer 2.806s, pure math
1.141s. Those receipts are bounded private tests, not a complete feature or
performance claim. Actual process ownership remains root-only and pending.

An intermediate added cancellation fixture incorrectly held one connection from
a writer pool that permits two. Its assertion failed at the expected-wait
barrier (`/tmp/otto-skill-score-physical.log`, scorer 2.840s); because scoring
could advance before that barrier, this run could reach real private Git and the
literal `never-execute` shell commands. It violated the worker process boundary
and is **not** a no-process receipt. The call and owned cleanup completed; only
private fixture paths were involved. The corrected fixture reduces its own
writer pool to one, holds that connection, asserts exclusive pool state before
starting, observes a real WaitCount increase before cancellation, and never
releases the connection until scoring has returned. That makes Git unreachable
in this control. Existing trusted `gitservice.Options` has no before-exec hook;
none was invented. No user/provider/source state was used, and no Rust build,
new dependency, schema change, or outward publication was added.

Coordinator actual runtime receipt: original source canceled-command/no-lint
fixture **PASS 3.084s**, `reports/local/skill-score-actual-private-cancel-no-lint.log`.
The byte-identical guarded `runtime_optin_test.go` is now physical under its
opt-in build tag. The coordinator executed actual private Git/shell/process-group
behavior; this does not certify unrelated Skill Eval generation, HTTP or UI.
