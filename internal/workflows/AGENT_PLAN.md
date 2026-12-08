# Actual agent/context node execution plan

Coordinator approved agent_prompt then prepare_context over the real shared
agentrun.Service/session manager/provider/context hosts, then Git PR integration.
This document records the approved typed dependencies and source obligations.
The former coordinator cache pause was resolved before implementation; the actual
agent/context checkpoint and verification scope are recorded in AGENT_CONTEXT.md.
Source remains read-only; private PTY/Git fixtures are coordinator-run only.
The API checkpoint is recorded in API_NODE.md before this work starts.

## Actual host and ownership

ServiceOptions.Agents *AgentHost is a concrete borrowed host containing
Turns *agentrun.Service, Manager *sessionmanager.Manager, Providers *meta.Registry,
Skills *skillinline.Resolver and captured Home string.
All must describe the same application session host; root supplies the existing
Database Assistant/Canvas turns service, manager, registry and context library.
No new manager, provider process factory, generic turn executor, fake response,
callback-based skill resolver or E2E canned-result branch. NewService copies trusted
facts and rejects incomplete host; constructor performs no provider/IO discovery.
Source stable explicit provider/model values and source run identity are retained.

Root always supplies captured private HOME; do not re-read process HOME. Source
StepProbe is Claude-only and uses canonical cwd plus the default Claude project
root. Preserve its scope while using captured private root facts; do not silently
scan installed profiles or invent all-provider activity. Use the shared ClaudeTail,
SubagentMetaCache, SubagentsCached and ProgressStamp. No transcript parser clone.
Manager.TranscriptRootsIn can preserve account/isolation facts; source default
StepProbe versus account-root behavior must be explicitly reconciled/documented,
not assumed identical. Existing PhaseLine is shared; phase identity has a private
agentrun helper, so request a narrow exported identity delegate if needed instead
of independently changing oracle rules.

The borrowed turn service already owns its workers. Workflows owns the call/context,
per-attempt phase/progress observation and associated-session teardown. Workflow
Close cancels and joins its observers/calls before shared turn Service.Close,
manager shutdown, bus or state. No background observer may survive its driver.

## Source behavior to implement

- Admission snapshots acting user (starter/latest changer/creator) and provider
  default once, as already available for API nodes. Run cwd is input nonblank
  working_directory tilde-expanded or workspace root; run base remains optional,
  never fabricated main. Existing repos/Jira blanket rejection must be replaced
  only as each actual context host is wired, not removed to pretend resolution.
- agent_prompt rejects blank prompt; explicit nonblank provider wins, model is
  trimmed/omitted when empty; prepend skills in source deduplicated skill/skills
  order through actual skillinline resolver. Preamble points at actual existing
  standing/step files, then prompt plus 4000-byte char-boundary input excerpt.
- node cwd exact precedence includes presence-versus-type quirks: cwd key presence
  suppresses params.working_directory even when wrong typed; string fallback may
  use input.working_directory; blank chosen string falls back to run cwd. Preserve
  source tilde behavior over captured home and actual workspace/repo preflight.
- Turn title `WF <name> · <step> · run <last6chars>` and meta source/run_id/wf_name/
  node_id/node_kind/cwd/model are exact. Append source WF_STEP_RULES completion
  protocol, including allowed delegated subagents and handoff LAST.
- wf_step_stall_secs is actual settings as_u64; default300s, zero selects source
  ten-hour stuck-idle. No fixture override in wire/settings. Shared actual oracle
  receives done file, transcript_fallback=false, quiet_done=nil, kill_on_stall=true,
  oracle=true, no reused session. Remove only this owned prior-attempt handoff.
- Session ready association is persisted/emitted immediately, and source phases
  stream alongside the real turn. PhaseFeed ignores repeated identities, logs
  identity at most once per five seconds, reports handoff once, bounds activity
  (40subagents,64charids,80chardescriptions,200charphase/hold), uses shared incremental
  transcript/sidecar probe off the caller's hot path, and preserves completion text.
- The existing per-node retry rules create fresh sessions. Successful steps stop
  only matching source=workflow/run_id sessions, suspend resumable providers, kill
  nonresumable; skip already-exited/reconnectable, keep_session and review-owned
  sessions. Failed/canceled attempts use actual owned cancellation cleanup; never
  stop an unrelated interactive session.
- Output includes actual reply/session_id/cwd plus nonnull repo_id/base/repos/
  worktree/pr/pr_branch from input. Loop children keep their actual iteration and
  inner index for file names, activity, checkpoints and resume; no top-level-only
  shortcut that silently loses inner metadata.

## prepare_context and Git sequence

prepare_context must use actual Issues.Repository, secrets and Tracker.GetIssueFull.
Source extract key precedence: explicit trimmed key trusted verbatim; scanned,
ASCII-uppercased jira_ticket; then prompt/msg scanned in original case. Account
selection preserves source explicit id, own Jira/Linear list, then all configured
fallback order. Missing token and fetch failures write the actual warning file;
require=true fails, otherwise returns diagnostic jira output. No successful fake
fetch. Source render_issue_md includes comments/links/attachments. Optional nonblank
prompt uses the exact same real agent phase; missing prompt never starts a session.
Future AgentHost needs actual Issues repo/client pool/SecretStore through a concrete
ContextHost, not a fetch-success callback. Its lifetime is borrowed from root.

Git admission requires actual registered repo resolution, dedicated branch/worktree
creation/checkpoint identity and registry files before agent execution. Existing
LocalGit methods cover ResolveBase/ChangedFiles/CommitAllIfDirty, but Git PR still
needs the source shared PR-draft prompt/parser and actual provider/model turn.
Draft mode is not a fabricated success. Native mutation fixtures stay root-owned,
private temp local repositories/bare remotes only. Remote publication tests use
private provider peers; user repositories/real remotes never run for verification.
Keep git_pr unsupported until the full source path actually executes.

## Tests and evidence

Selected exact source cases/assertions/hashes are retained in
agent-plan-source.json; all remain pending. Pure first RED covers title/meta,
provider/model/cwd/skill ordering, source rules/stall, PhaseFeed identities/log caps,
activity bounds/completion strings, context/Jira parsing/rendering and stop-session
policy. Actual SQLite tests cover ownership association, cancellation/retry, done-file
clearing, context/checkpoint persistence, actor authority and Close joining.

Stage gated private native test-binary PTY fixtures with actual manager/registry/
turn service, native transcript/handoff writes, multiple delegated sidecars and
source model args. Coordinator runs them after source/fixture isolation review;
ordinary worker gates skip before process construction. No installed commercial CLI
or profile, remote API, source checkout write, synthetic AgentResult or silent
success fallback. Source E2E sentinels may be modeled only by isolated fixture
transcript events, never production canned output. Complete source/UI assertion
parity and native idle/resource obligations remain separate evidence.
