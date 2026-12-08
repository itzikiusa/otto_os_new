# Skill review runtime checkpoint

Pinned source: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`,
`crates/otto-server/src/skill_review.rs`, its original recovery unit tests,
and the shared `otto-agent-run/src/fanout.rs`.

The concrete runtime borrows the same SQLite store, Review repository,
workspace roles, session manager, agent turns, provider registry/resolver,
Orchestrator, library, trust store, captured Home/transcript roots and event bus.
Construction is inert. Actual same-store/registry/Home observations reject
foreign dependencies before admission. It owns accepted background work and
joins it before these borrowed services may close. A timed-out Close retains
ownership and can be retried.

`Start`, `Get`, `List`, `Cancel`, `Delete`, `Retry`, and `Apply` are physical.
Static review and all file preparation use real private files/SQLite in tests.
The agent paths use the real manager and Orchestrator; no successful substitute
runner exists. Reviewer output is checked before transcript fallback, session
exit, waiting state, and the fixed one-hour timeout. The summarizer is the real
600-second headless turn with the source deterministic merge fallback. The
fixer edits the original source directory, preserving the source editable-path
and bundled rejection rules.

Reviewer fan-out reuses `agentrun.RunFanoutUntil`: completion ordering,
per-reviewer panic isolation, join of all accepted reviewers, and one independent
user-cancel check after fan-in. User cancellation uses a separate atomic flag;
owner cancellation still interrupts and joins work. A user cancellation after
fan-in can leave the parent cancelled while the already admitted summary is
published, matching source behavior.

## Evidence and limits

The source assertion map is `internal/skillrepo/testdata/source-cases.json`.
Seven original staging groups and five original recovery groups have concrete
private tests. The static-review crate's separate fourteen groups are mapped
by `internal/skillstatic/source-cases.json`; the extra multibyte proximity group
is tracked separately. Review DAO's five original groups use the real production
migrations and SQLite foreign keys. Additional tests cover strict output
parsing, Unicode lowercasing, foreign dependencies, event ordering, source
summary refresh, and ownership fences.

Two independently observed defects are retained as regressions:

* `/tmp/otto-skillreview-real-fanout-panic-red.log`: local goroutine fan-out
  propagated a private pre-PTY hook panic. The unchanged regression now checks
  isolation and Close retention until another accepted startup releases.
* `/tmp/otto-skillreview-late-summary-red.log`: using context cancellation as the
  source user flag lost the summary after fan-in. The unchanged regression
  checks cancelled parent status plus persisted fallback and summarizer error.

The staged full SkillReview race passed in 3.355 seconds. The promoted normal
graph then passed shared Serde/model/repository/runtime race checks in
1.249/1.121/5.230/3.226 seconds, respectively
(`/tmp/otto-skills-review-promoted-final-race.log`). A production daemon and
SkillReview build completed with exit 0
(`/tmp/otto-skills-review-promoted-build.log`). These tests stop real
manager startup at private pre-PTY hooks or fail genuine registry lookup;
summary-failure fixtures close the actual Orchestrator runner before invocation.
They do not prove actual provider/PTY behavior. Root-owned opt-in executable
fixtures, HTTP extraction and route mounting, the Eval execution pipeline, and
Lab runtime remain separate work and are not claimed complete by this checkpoint.
