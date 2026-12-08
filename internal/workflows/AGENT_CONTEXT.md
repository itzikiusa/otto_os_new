# Managed agent and issue context checkpoint

`agent_prompt` and `prepare_context` now execute through concrete borrowed hosts.
The immutable source inventory remains unchanged: this checkpoint does not certify
all 297 Rust cases, 92 TypeScript cases or their individual assertions.
`testdata/agent-context-coverage.json` records source references, implementation
hashes and the retained evidence. Historical API/HTTP packets remain snapshots.

## Managed agent ownership

`ServiceOptions.Agents` requires `AgentHost{Turns, Manager, Providers, Skills,
Home}`. The composition root supplies the same actual turn service, manager,
provider registry and skill-inline resolver used by its other managed features,
plus captured private HOME. The constructor copies the host facts, rejects missing
dependencies and requires the actual default-provider resolver. These services
do not expose all their internal dependency identities; matching them is a
composition-root obligation, not a pointer relationship independently validated
by the leaf constructor.

The additive `agentrun.RunOwnedSessionTurnWith` delegates to the existing runner
with cancellation and deadline joins enabled. Oracle, completion, phase and result
options remain those of the source workflow. Tests block actual manager startup
beyond cancellation/deadline and verify the call cannot release callback ownership
early. Ordinary/manual runner timeout behavior remains independently tested.

`nodes_agent.go` uses the actual run actor, admission-time default provider,
source stall setting, standing context files and inline skills. Fresh sessions
receive source metadata/model and completion rules. A typed internal scope keeps
loop iteration and duplicate-name index intact; no filename is inferred from the
synthetic node id. Ready associations and phase/activity snapshots reach actual
SQLite/events while the driver is blocked. The owned runner joins callbacks
before the driver resumes. Each attempt clears only its named handoff path.

Successful sessions are stopped only when source/run metadata matches this run.
Missing, unrelated, exited and reconnectable sessions are skipped. A resumable
provider is suspended; other providers are killed. Source `keep_session` and
review-owned exceptions remain distinct. Source exact live-log retention across
all retries and every original assertion still require the full assertion map.

The activity probe reuses `transcript.ClaudeTail`, `agentrun.SubagentMetaCache`,
`SubagentsCached` and `ProgressStamp`. It preserves the source observer's default
Claude project root under captured HOME and canonical cwd. The actual turn oracle
separately resolves manager/account roots. The two source paths are deliberately
not normalized into one. Five-second probe/log floors and 40/64/80/200 activity
bounds follow `workflow_engine.rs` PhaseFeed.

The actual Claude fixture originally guessed a child-completed annotation would
be logged after a handoff. The source oracle selects handoff/idle phases before
Subagents, and the source feed adds that annotation only to Subagents. The retained
failed log documents this test correction. The corrected fixture still requires
real pending-child activity, a running parent while pending, exact handoff/20s
idle/completion messages and final success. No production timeout was shortened.

## Issue context

`ServiceOptions.Context` requires `WorkflowContextHost{Issues, Clients, Secrets}`
from the actual Issues host. It creates no replacement repository/client pool or
credential store. Workflows must close its calls before the borrowed Issues host
closes idle clients, and before credentials/state are released.

Key extraction follows source precedence: trusted explicit key; ASCII-uppercased
scanned `jira_ticket`; then case-sensitive prompt/msg scanning. Explicit account
id is used alone, without an extra owner restriction. Otherwise actual own
Jira/Linear accounts are tried oldest first, then all configured accounts when
none are available. Actual `Tracker.GetIssueFull` fetches the issue. Missing token
and fetch failures write the source warning markdown and diagnostic output;
`require:true` fails. No key emits `found:false` and makes no fetch. Only an
optional nonblank trimmed prompt invokes the same real managed agent phase.

Full markdown includes description, nonblank fields, comments, links and attachment
metadata. The source required-failure message uses typed Rust Map debug output,
in insertion order because the source server enables serde_json preserve_order
through otto-design. String quoting delegates to existing `rustdebug.Quote`.

Private tests use real SQLite, a private synthetic secret store and an allocated
Jira HTTP peer, and verify exact rendering, account selection, warning/required
behavior and cancel/join of an in-flight request. The optional managed-agent
context fixture is gated for coordinator execution and passed there (package
3.235s/test1.77s), retaining actual reply, refs, session association and trimmed
optional prompt through the same managed agent host.

## Verification scope

The full bounded leaf race gate passed: workflows 27.160s, workflowhttp 7.857s,
providerresolve 1.511s, 148 passing test events. Native/process fixtures were skipped
in that worker command. The coordinator separately ran real private test-binary
PTY fixtures: handoff/association/model/suspend and Close join/kill (package
3.453s); duplicate loop paths/checkpoints (test3.12s); real Claude parent/child
transcripts with source 20s idle confirmation (package26.425s/test24.96s).
Only disposable fixture roots were used, with no installed commercial CLI or
source/user profile. The coordinator also verified the exact shared managed-turn
host via its closed-service admission result (2.045s) and mounted its actual host.

With both actual hosts configured, twelve runtime kinds have concrete execution
paths. Fourteen kinds, multi-repository Git admission, Git PR drafting/publication,
automatic recovery/triggers, generator/conversion routes and product-preview
publication remain separate work. The coordinator wired the same actual Context
and AgentHost into the app and verified selected shared-host gates (3.629s includes
other wiring selections); the full daemon integration gate remains separate.
Whole-app resources, native
desktop behavior, UI coverage and complete source assertion parity are unclaimed.
