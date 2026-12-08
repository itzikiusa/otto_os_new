# Run With Otto implementation and evidence

The pinned source is `1f2ef5417569cd885d4768c34f10deca770c4b6d`.
`full-source-inventory.json` retains source file hashes, functions and declared
cases; `source-tests.json` maps the original four publication/provisioning cases
(27 static assertion sites). `runtime-evidence.json` records scoped reports and
hashes. Original source inventories are not rebaselined to the Go implementation.
This checkpoint is not a whole-feature, native UI or resource certificate.

## Concrete implementation

`internal/runwithottorepo` owns the actual selected SQLite DAO, source enums,
COALESCE/null patch behavior, CAS/status/event/list/resumption operations and
readback. `repository_alias.go` retains the Run-facing type/API names. The same
repository is borrowed by Review for durable before-spawn run association.

`Service` borrows the actual same-store Proof service, secret reader and isolated
state directory. Provisioning durably records base/branch/path before checkout;
legacy worktrees without a base fail honestly. The actual detached LocalGit add
owns its lock and lifetime after caller cancellation, and Close joins it.
RemoveWorktree retains the branch. Publication checks live Task Proof identity,
repairs its repository link and recomputes source policy, verifies captured
HEAD/branch/diff and source exact runtime-only exceptions, decodes the saved
draft including optional session_id, pushes the proved object before the real
bound-provider call, and persists URL/note with source best-effort boundaries.
The process-wide claim prevents concurrent publication; cached proof status
cannot authorize it. Source partial outward success is not falsely rolled back.

`Sources` implements all nine source kinds using actual selected repositories,
Issues client pool, provider/account ordering, source scopes and redaction/UTF8
caps. Product uses the shared neutral `productrepo`; no duplicate Product DAO.
Concrete source request/ref/decision/context packet and serde schema rules are
in `source_pure.go` and `requests.go`.

`Runtime` requires actual shared Orchestrator, managed turns/Manager, provider
resolver, Review, Goal service, budgets, Workgraph, events, transports, notices,
secrets and Proof. No stage callback stands in for these producers. Actual stages
resolve/provision, execute single-agent or Goal, assemble/recompute Proof, launch
and wait for real Review, await approval, then use the shared managed DraftPRForRun.
Goal polling retains source two-second cadence and 7200 iterations; only succeeded
is accepted. Review waits subscribe before reading and preserve source timeout,
actual child cancellation and cleanup join. Draft metadata records source/run_id
before the actual managed turn. Source isolated E2E mode remains a gap.

Controls preserve CAS/terminal outcomes, actual branch/worktree behavior and
recorded-child ownership. Shutdown fences admission, cancels, joins accepted
stages, then snapshots retained owned IDs and retires only recorded children.
It never scans unrelated runs/reviews/goals. Three independently reproduced
lifecycle defects were fixed with unchanged regressions: original Body.Close,
retained owned run IDs after inflight retirement, and the post-join ownership
snapshot. `docs/reviews/run-with-otto-independent-review.md` records those findings
and independent normal-package race PASS8.845s. Later completed-owner retirement
is separate: passive terminal/claim/session/Review and all-generation Goal cleanup
proof is required before pruning, on claim release or existing30s supervisor.
Live visible sessions and unfinished children remain owned. No history cap,
extra timer or global Stop is introduced.

`RecoverInterrupted` fails only lost executing/reviewing work, emits actual
updates, projects to Workgraph and is idempotent. The source immediate/30-second
supervisor owns read scan cancellation/join. It does not replace actual stages.
RunNotices remains the shared automation listener for Workflow/Goal events;
source does not add OttoRunUpdated to that listener.

Eight protected method/path pairs use actual authentication, feature grants and
workspace RoleChecker with source extractor/IDOR ordering,2MiB body bound,
UTF8/query/duplicate-field rules and HEAD suppression. ChannelRunTrigger uses the
actual Bridge's prior allowed-users check and actual thread-bound run decisions.
Public RunWebhook uses the same concrete Channels constant-time key guard and
Bridge root, preserving Path→raw2MiB Bytes→key→JSON→onboarding→repo scope→Launch.
It ignores normal Otto bearer auth and cannot accept an arbitrary actor/title.
A private positive fixture proves accepted202 with a real Bridge and actual
asynchronous source failure when no repo exists; it does not fabricate an agent
pipeline.

## Verified scope

- Four original source publication/provisioning cases and detached cancellation
  passed in root's actual private Git run. That combined report also retained an
  additional fixture foreign-key setup failure, so its package exit1 is not
  reported as green. The corrected additional actual bare-Git/GitLab publication
  test passed2.060s/test0.61s in
  `reports/local/run-with-otto-actual-private-publication-corrected.log`.
- Actual source/worktree/proof stage passed2.089s/test0.47s in
  `reports/local/runwithotto-actual-source-provision-proof.log`.
- Actual managed execution stage passed3.596s/test1.95s in
  `reports/local/runwithotto-actual-managed-execution-stage.log`.
- Actual complete single-agent pipeline passed7.790s/test6.12s in
  `reports/local/runwithotto-actual-complete-pipeline-source-events.log`: real
  resolve/context/worktree, owned managed execution, derived Proof, actual Review
  and summarizer, human approval, actual draft JSON, source nine-state visibility,
  session metadata/ownership and shutdown. The owned CLI is synthetic protocol
  machinery; no installed CLI, real provider/publication or UI is implied.
- Full normal Run+neutral DAO private race gate63PASS0FAIL0SKIP:
  `reports/local/runwithotto-runtime-retirement-final-private.jsonl`, Run9.808s,
  neutral DAO3.505s. Earlier49-case and focused gates remain in evidence history.

Two full-pipeline fixture failures remain retained:45.835s on invalid nested JSON
because printf interpreted the fixture's format backslashes, and6.691s after
actually completing because the fixture incorrectly required stage_enter for
DraftingPR. Fixes changed fixtures only: json.Marshal envelope + printf '%s', and
source Approve's real approval event with old awaiting_approval status plus actual
DraftingPR bus update. Runtime timers, providers, outcomes and all nine visible
state assertions were retained; no extra production event was invented.

## Composition and remaining boundaries

The NEW daemon helper is privately verified before root application mount
(8PASS/0FAIL/0SKIP, daemon3.532s,
`reports/local/runwithotto-host-final-corrected.jsonl`).
It borrows the same graph/Proof/Review/Goals/turns/issues/budgets/transports owners,
performs critical recovery before HTTP admission, then owns the source30s
supervisor. Public webhook construction occurs after Channels to break the real
Run-trigger/Bridge dependency cycle. Root owns final boot/mount/Close ordering.

Post-helper/accessor full normal Run+neutral DAO gate passed65/0/0
(Run10.385s/DAO3.222s), `reports/local/runwithotto-posthost-private.jsonl`.
The initial published helper gate retained a cancellation ordering failure: the
Runtime's DB wait observed owner cancellation before startup's AfterFunc ran.
The narrow fix also recognizes the already-cancelled owner context; original
startup/Close predicates remain unchanged.

Remaining claims are explicit: source isolated E2E mode; full Run Goal-mode actual
pipeline; remaining source assertion reconciliation and independent whole-feature
review; root application mount, UI flows, build/distribution/CPU/RAM targets.
No rating or full-source assertion certification follows from scoped green gates.
