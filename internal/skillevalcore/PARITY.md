# Skills Evaluator pure core

This package ports only the deterministic helper slice of pinned `crates/otto-server/src/skill_eval.rs` revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`: safe names/short IDs (137–175), findings/capture/verdict/improvement/severity/merge/diff helpers (517–968, including the adjacent RawFinding DTO), and history/install/summary/prompts/default config (1841–2075). There is no provider/session runner, git/archive process, proof publisher, HTTP router, live cancellation registry or scheduler here. Those remain the actual runtime owner's responsibility.

The API was agreed with that owner before edits. Findings and validation/config types come from the frozen `internal/skillmodel`; no duplicate public domain models or JSON parser were introduced. Local source-private shapes are `AgentOutcome{SessionID,Text,Errored}`, `Improvement{BaseIter,Skill,Summary}`, `HistoryEntry{Index,Body,Score}` and exact tuple-shaped `DimensionFinding{Validation,Finding}`.

`ParseFindings` uses the existing strict Serde Value prefix visitor at the first `[`/`{`, materializes object duplicates with last-key precedence, then applies the typed RawFinding schema. It accepts explicit clean `[]`, fences/prose suffixes and the `findings` wrapper, while retaining missing/malformed output as `false`; dropping an invalid item cannot create a clean pass. Severity defaults to `info`, issue/body/message and suggestion/fix use first trimmed nonempty text, and location uses source Option precedence (an explicit empty string wins over path). `ParseImprovement` intentionally uses direct typed parsing between the first/last braces, preserving its different duplicate/unknown-field rules. No core f32 score field exists; f64 verdict scores remain source f64 and model serialization stays shared.

`ReadCaptureOutput` requires valid UTF-8; incomplete validator files remain in place. A complete accepted file is removed best-effort, matching source. `RecordValidationPass` scores only a non-errored explicit findings verdict. `FinishValidation` reports missing passes as error/zero, preserves the source note wording, and does not silently repair the zero-required-passes NaN quirk. Runtime request validation must enforce its own source limits.

Finding union preserves insertion order/first location, upgrades only severity rank and fills only a missing suggestion. Keys use full Unicode lowercase, source whitespace splitting and an 80-Unicode-scalar cap. Diff uses the source common-end trimming, delete-first LCS ties, four-million middle-cell cutoff, original hunk grouping and Rust line-ending behavior. It deliberately keeps source output quirks rather than substituting another diff engine.

`BestIter` retains partial-order/NaN and latest-index tie behavior; an empty history chooses1. `InstallSkill` writes only the caller-selected worktree path, with source raw PathBuf joins and best-effort errors; it adds no new confinement rule. The caller owns skill-name/source authorization. Summary/prompt caps count Unicode scalars. Prompt instructions and default validation criteria were extracted from the source literals with Rust line-continuation semantics, preserving their exact text. Prompt fixtures are static source-literal bindings, **not** results of a Rust executable/oracle run.

## Evidence

Tests were staged off the shared graph using `/tmp/otto-skillevalcore-red-overlay.json`; missing helper APIs were observed RED before production implementation. The full private pure-package race gate then passed, exit0, **1.267s**, **89.7% statement coverage**:

```sh
GOMAXPROCS=2 ./dev/go test -p 2 -race -coverprofile=reports/local/skillevalcore-private.cover ./internal/skillevalcore -count=1 -timeout=30s
```

`source-cases.json` retains **11 original complete pure cases /39 individual source assertion macros**: eight cases from `skill_eval.rs` and three from `skill_eval_output_tests.rs`. Every macro expression and source coordinate is retained with hashes; the mapped Go tests preserve each obligation and its vectors. File/case/fixture integrity is checked separately from behavior. This inventory is evidence mapping, not an independent source certification.

The mixed source proof-publication case contributes only the separately labeled `FinishValidation` status/score portion for all seven transcript combinations. Its actual repository/rescore/proof artifact/publication assertions remain pending with the runtime owner. The completion-order output case likewise remains a runtime obligation: this package separately preserves its two prompt dimension-label assertions using static tuple inputs and does not claim async ordering proof. Other rating/retry/command/runtime output cases are outside this slice.

Supplemental controls cover Unicode/key/null/duplicate boundaries, exact source prompt fixtures, a6000-scalar diff cap, first-location/severity union behavior, source default config, private best-effort skill-file writing, summary output and CRLF/final-newline diff behavior. No actual provider, native API, child process, Git command, external system or user profile was used. The test files and generated skill files live only under private temporary directories.
