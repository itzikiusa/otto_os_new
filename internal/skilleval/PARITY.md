# Skills Eval runtime

Pinned source: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`otto-server/src/skill_eval.rs`, its recovery/output/unit tests, and
`eval_lab_routes.rs`. Models, source scalar conversions, repositories, static
review, evaluator pure helpers, and scoring use their existing shared packages.
The complete family ledger is `internal/skillrepo/testdata/source-cases.json`.

## Concrete ownership and APIs

`NewRuntime` is inert. It borrows the actual Store, Evals/Golden/Matrices,
workspaces/roles, Manager, Turns, Orchestrator, registry/resolver, Library,
Trust, scoring, Proof, Git, and event bus. Required dependencies validate their
available store/bus/provider/Home bindings. It owns admitted calls and workers;
`Close(ctx)` fences admission, cancels, and joins them, retaining ownership when
its caller times out. Close the HTTP owner first, then this runtime, before
shared execution services, Store, and bus. It creates only a same-store notice
repository/service facade, not another runner or authority.

Public operations: Start, Get, List, Cancel, CancelRun, Delete, Config, SetConfig,
Sources, PromoteGate, Promote, IterationScore, IterationProof, ImplDiff, Rate,
Regression, RetryValidation, RunGolden, StartMatrix, CancelMatrix, Wait and Close.
`MatrixView` is a shared lazy DAO projection for HTTP and matrix cancellation.
The HTTP boundary still owns credentials, feature grants, JSON extraction, and
root/human checks for configuration writes. `Promote` itself unconditionally
requires root authority then human credentials before taking the publication
lock or reading an evaluation, including when force is false.

The real implementation path uses hardened Git worktrees, actual skill staging,
trust, Manager session creation and capture, concurrent validators, improvements,
and shared scoring/Proof publication. Score-only uses the original target
semantics. Capture preserves file-first completion, transcript fallback,
waiting/exit handling, 7200/3600-second source deadlines and cancellation flags.
User cancellation persists before signaling workers. Pending rating/retry
snapshots retain non-human signals, invalidate headlines and promotion, and
publish final evidence before scores. Publication and promotion share the
process-wide scoring lock. Retry registration is identity-safe and precedes
asynchronous preparation; local diff preparation remains outside that lock.

Matrix creation validates every cell and work budget before any matrix/session
row. A launch failure preserves the source partial-launch behavior and marks the
matrix error. Cancellation does not hide cell-read or durable cancellation
failures. Regression uses the shared literal longest-prefix repo lookup, falling
back to workspace identity on missing registration/read failure. Stored score
and proof GET bodies follow actual source implementations: they do not rerun
commands or recompute the pack merely because the source comments suggest it.

Captured `Home` is the launch home. `ProviderHome *string` separately represents
source environment HOME for source listing; nil gives no provider roots.
`Roots.CodexHome` captures CODEX_HOME. Provider roots share
`contextengine.ProviderSkillRoot`; source resolution intentionally keeps the
source's separate `~/.<provider>/skills` rule, including `.agy`.

## Evidence and limits

Normal production build of Eval, scoring, and daemon completed with exit 0:
`/tmp/otto-skilleval-full-methods-build.log`.

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 \
  ./internal/skilleval ./internal/skillevalscore ./internal/skillmodel \
  ./internal/skillrepo -count=1
```

Passed 7.504/2.944/1.241/5.332 seconds respectively, retained in
`/tmp/otto-skilleval-full-methods-race.log`. Additional exact publication-lock,
best-iteration reselection, late-stop and retry-identity tests passed 2.396s in
`/tmp/otto-skilleval-source-serialization.log`. The named-source ledger presently
maps 90 of 96 groups to private tests; six remain explicitly pending. Its 413
named assertion sites plus six shared `assert_commands` sites are lexical
source counts, not executed process counts. The helper sites and callers are
recorded separately and reproducibly by `collect-source-assertions.py`.

Private tests use production migrations, foreign keys, actual repositories,
Proof evidence, event bus and execution service objects. They exercise early
source failures or private startup barriers; the shared private fixture closes
the real Orchestrator runner and configures an unavailable Git executable.
They do not certify provider/PTY/command execution, crash-WAL recovery, native
process cancellation, complete HTTP mounting or the whole Skills family.
Those require separate root-owned executable fixtures.

An earlier private matrix/golden fixture incorrectly assumed a nil score-only
target fails before Git. Source defaults it to working, and that run reached
Git reads inside owned temporary workspaces. Its failed assertion is retained
as a tool-transcript copy at `/tmp/otto-skilleval-publication-first-red.log`
(the original log filename was reused). The corrected fixtures explicitly use
a path target with a missing path, the established pre-Git source rejection;
production target semantics were unchanged. This incident is not reported as
no-process evidence.

## Root actual checkpoint and open early-exit lead

`reports/local/skill-eval-actual-private-pipeline-crash-wal.log` records an
actual crash/WAL recovery pass (0.43s) and clean managed implementation/validator
pipeline pass (13.72s). Its malformed-validator variant failed at the unchanged
20-second caller deadline (20.58s); the package failed overall. These successful
subcases are not an all-green pipeline receipt.

The malformed fixture originally exited as soon as it read the result-path line,
before consuming the full pasted prompt. The durable slot remained running and
the validator's live handle was gone, leaving the call in the prompt-submission
region before capture could observe the missing handle. A fixture-only revision
now stores the path, consumes the final submitted source-prompt line, writes an
explicit acknowledgment, publishes malformed output and exits. It adds no sleep,
changes no production behavior or deadline, and keeps every malformed-result
assertion. Root replay of that exact revision passed test6.15s/package7.633s:
`reports/local/skill-eval-actual-private-malformed-prompt-ack.log`. This
closes the malformed-capture failure-evidence case for the corrected full-prompt
fixture; the prior failed run remains retained.

Premature agent exit during prompt submission remains a separate, unclosed
robustness lead. The revised normal interaction fixture does not certify or fix
that early-exit path.

The original scorer command-kill/no-lint source case already passed root in
3.084s (test1.45s). See
`reports/local/skill-score-runtime-inherited-provenance.json`: the prior service
snapshot is exactly reconstructed by reversing only the approved neutral repo
lookup forwarding; command/cancellation bytes match. The test was author-attested
as promoted by rename without edits; no independent pre-run test hash was
captured. This inherited receipt does not certify the rest of Eval execution.


## Captured temporary roots

`RuntimeOptions.TempRoots *sourcetemp.Roots` snapshots the source's separate
standard OS-path and UTF-8 result-file roots. When nil, the prior explicit
`TempDir` override remains authoritative for both paths. An explicit captured
empty root remains valid and relative. Standard selects archive extraction and
managed worktrees; UTF8 selects result files. Git and skill installation retain
raw OS path bytes; the subsequent trust/session/SQL path uses Rust-compatible
lossy UTF-8 conversion, matching `PathBuf::to_string_lossy`. Cleanup still uses
source path-identity rules, including mismatch with invalid-byte stored text.
`OTTO_SKILLEVAL_DIR` is a separate scratch override: valid UTF-8, trimmed and
nonempty; otherwise `HOME/Otto/SkillsEvaluator`.

Missing-API RED: `/tmp/otto-skilleval-temp-api-red.log`. The following semantic
RED isolated the existing invalid-UTF-8 scratch override error:
`/tmp/otto-skilleval-temp-semantic-red.log` (0.873s). All assertions retained;
full private/pure/SQLite race then passed sourcetemp1.234s/Eval8.360s in
`/tmp/otto-skilleval-captured-temp-roots-race.log`. This does not execute a native
query, Git, PTY, or agent process. Root-only Darwin fallback evidence remains
separate in `internal/sourcetemp/PARITY.md`.
