# Shared PR draft helpers

This leaf ports the shared prompt/parser portion of source
`crates/otto-server/src/modules/pr_draft.rs`. `source-inventory.json` records the
whole source hashes and the five original pure tests, including all 16 original
assertion expectations. The corresponding pure Go tests pass under race detection
(1.277s). This is a focused checkpoint, not certification of the source Git HTTP
or workflow family.

`JiraKeyFromBranch` deliberately uses the source PR scanner, whose shape differs
from the workflow chat/context scanners. Subject/commit prefix helpers preserve
the body. PR reply extraction delegates to the shared string-aware JSON extractor;
skill composition delegates to the real skill-inline helper. No shared JSON
scanner, quote formatter, agent runner or Git command builder is copied here.

`BuildForRepo` accepts actual `*gitservice.LocalGit` and `*skillinline.Resolver`.
It resolves the source/base, requests at most 80,000 diff bytes through the actual
bounded Git process layer, slices the prompt at 40,000 bytes on a UTF-8 boundary,
and adds the source truncation notice. Named heads use the additive
`LocalGit.RangeDiffTextCapped` delegate. That method shares the existing guard,
commit-ref verification, diff arguments and bounded capture implementation.
Source current-tree and explicit-head no-change diagnostics remain distinct.

The worker verified option-like refs are refused before any Git command with a
deliberately nonexistent executable (race1.280s). Actual private repository tests
are staged behind `OTTO_WORKFLOW_GIT_NATIVE=1`; the coordinator executes them.
They check that a named head excludes the checked-out branch and dirty tree,
unknown/option-like refs fail, capped output stops, and real prompts choose the
correct diff and uncommitted-work diagnostic. No actual Git execution by the
worker is claimed.

The leaf produces prompts and parses actual replies. It neither launches an
agent nor creates/pushes a PR. Workflow target/repo/worktree admission, actual
nil-handoff agent turns, provider/account ownership, proof, push, creation and
event/cache side effects remain integration work. Existing `git_pr` stays
explicitly unsupported until those paths are real and privately verified.
