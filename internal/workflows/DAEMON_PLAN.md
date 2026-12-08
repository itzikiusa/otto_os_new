# Workflow daemon composition proposal

Plan only; coordinator review and application edits required. The current checkpoint
implements eight node kinds and 31 HTTP method bindings. Eighteen kinds, generator,
scheduled-task conversion and automatic trigger consumers remain pending. Mounting
CRUD must not advertise those as complete. NODES.md records the private race gate.

## Borrow the actual application objects

Proposed daemon-owned helper `composeWorkflows` returns a runtime owning the handler,
service, a child lifecycle and eventual trigger tasks. It must receive the selected
state.Store, token authenticator, actual access/grant policy, shared event bus,
workspace repo, Git store/options, session manager, provider registry, usage runtime,
captured private home, selected owned data directory and validated bound API origin.
These are constructor inputs, not a new environment/settings discovery pass.

- Construct NewStore, NewTriggersStore and NewProgressStore over the SAME selected
  state.Store. Borrow them in Service and HTTP; HTTPHostMatches checks the actual
  instances. No second database/profile, migration writer or fake DAO.
- Borrow `usageRuntime.budgets` over its actual `usageRuntime.engine`; no second
  usage engine or canned SpendReader. NewService already rejects missing budget;
  budget_gate additionally requires concrete usage/budget.Service.
- Construct providerresolve.New(selectedStore, providers), where providers is the
  exact meta.Registry pointer passed to mountSessions/sessionmanager.New. The
  Manager's registry is private; pass the captured pointer from application boot,
  rather than add a competing registry or assume Claude is enabled. Use the shared
  ResolveDefaultIgnoringSettingsError workflow method. Settings errors do not erase
  a valid workspace default. Resolve once per started run.
- Borrow workspaces.New(selectedStore), the actual gitservice.Store and events.Bus.
  A fresh stateless Git store wrapper over the same state is acceptable; its rows
  and secret/command configuration must match the actual Git host. Do not fabricate
  registration or call a UI/read-directory approximation.
- Service Lifecycle is daemon-owned, not an incoming request context. Default
  MaxParallelRuns is source two; any boot setting must be captured once. Clock nil
  selects real timers. Do not expose fixture clocks or timeout overrides to HTTP.
- HTTP Resolve uses the existing token authenticator and preserves auth.Context
  credential provenance. Policy is workflowhttp.NewPolicy(selectedStore), with the
  actual grants/access tables. Do not inject allow-all feature/workspace callbacks.
- HTTP DataDir and Service DataDir must be the same protected profile directory.
  Private context files stay under that owned directory. Keep root host guards,
  CORS and selected listener origin; do not expose a second listener.

Eight kinds do not start agent sessions, but retain the actual manager/registry in
composition for reviewed future hosts. public origin and private home are required
for future agent/context/publication callbacks; mere injection does not implement
those hosts. Constructor and cleanup must fail if an actually required dependency
is absent, rather than silently enable a partial adapter.

One current seam needs an explicit coordinator decision before claiming captured
HOME isolation: workflowhttp/location.go expands `~` with os.UserHomeDir. Existing
GitOptions control subprocess configuration, but not this expansion. Introduce an
additive captured-home location option after a private regression RED, or document
and test the intended daemon process HOME invariant. Do not mutate process-wide
HOME during concurrent tests or claim the current function uses BootOptions.Home.

## Exact dispatcher and policy

Wrap the existing application handler with workflow Handler.Handles/ServeHTTP;
fall through all unimplemented paths. Preserve static-first matching, 404 versus
405/Allow, HEAD extraction/error behavior, body limits and HTTP.Close admission
fence. A root route mount must not register generator or convertScheduled as a
placeholder. Actual bindings are recorded in workflowhttp/phase3-coverage.json;
TestSupportedRegistryHas31ExactMethods freezes the implemented method matrix.

The webhook POST is public only for the exact source token route; actual token
lookup, idle admission CAS and input sanitation remain in its real handler.
All other bindings authenticate before method fallback, then enforce actual feature
and workspace grants. Node catalog is feature-exempt after authentication; templates
always need view, while source non-GET methods (including HEAD) use edit where
specified. Approval requires real human credentials before read-only checks.
Managed writable sessions retain their actual session/workspace provenance.
Graph restore/PATCH/retry retain conditional human checks. A bearer parser alone
must not erase those credential types. Keep public exception within existing outer
host/origin controls, not a broad `/workflows/*` auth bypass.

Root private composition tests should register an actual workspace/repo row, create
and run a utility graph through the HTTP handler, exercise actual Usage budget
warning/block, park and human-approve a gate, and reject a managed credential.
Use a selected temporary SQLite profile and isolated actual usage fixture adapter.
No copied production settings may cause provider/trigger execution in validation.

## Native Git location preflight, source mapping and isolation

Authoritative source: crates/otto-workflows/src/location.rs. HTTP location.go ports
workflow-specific policy; repodirectory.Resolver is not a substitute: it additionally
requires GitView/workspace visibility and has different reference matching rules.
Source workflow permits a registered repository from ANY workspace without an
extra Git capability check.

| Source rule | Existing implementation / remaining fixture |
| --- | --- |
| Absolute path, `~` expansion, canonical existing path | ensurePath; capture-home decision above |
| Missing tail canonicalizes deepest existing ancestor; rejects `..` on failed canonicalization | ensurePath; private filesystem tests |
| Workspace root/descendant accepted | ensurePath, existing HTTP gate |
| Registered repo in any workspace/descendant accepted | location + ensurePath, TestRegisteredLocationAnyWorkspaceWithoutGitCapability |
| Linked worktree outside registered repo accepted only when git common-dir parent identifies registered repo | hardened LocalGit.RunRead `rev-parse --path-format=absolute --git-common-dir`; actual Git fixture pending root |
| Existing outside directory allowed only root-human manual invocation | source caller flag plus ensurePath; native fallback fixture pending root |
| Relative/missing outside/file/root/unsafe parent segments rejected | ensurePath; actual root-human fallback assertions required |
| Input repo_id, repo name/id and worktree paths all validated | location/ParseRepoEntries; do not impose another workspace restriction |

Proposed opt-in root native test (code-only until root authorizes):
`GOMAXPROCS=2 dev/go test -p 2 -race ./internal/workflowhttp -run TestActualLinkedWorktreeLocationPreflight -count=1`.
This test does not exist yet; do not report that command as executed.
Fixture owns a private temp HOME/config/DB/workspace/main repository, makes one
local commit and `git worktree add` into a sibling owned directory, registers ONLY
the main repo in another workspace, then calls real workflow HTTP preflight.
Use actual gitcmd hardened builder/LocalGit; source Git remains untouched. Set
fixture-only author identity and hooks directory; disable global/system config,
prompting, SSH, protocol/network and credentials. No clone/fetch/push/remote API.
Assert linked child acceptance; unrelated repo/sibling and spoof `.git` common-dir
refusal; symlink canonical escape handling; root-human manual exception versus
managed/webhook refusal; registered-any-workspace acceptance without GitView.
All mutations stay below fixture root. Cleanup only owned paths after every Git
child has exited; no installed/user repository, HOME or profile discovery.

## Startup, recovery and shutdown ownership

Source boot/recovery.rs:149–169 reconciles interrupted executing rows before queued
resume and before serving; pending rows protect worktrees from the later stale
worktree sweep. The current NewService deliberately starts no copied durable rows.
Explicit Service.Recover performs actual classification/CAS/queue admission.
Root must first decide profile adoption/start policy: a migrated/copied enabled row
is not implicit permission to resume external side effects. Validation mode must
never auto-recover/run copied workflows. Do not silently call Recover from New.
Once explicitly enabled for a real profile, reconcile/resume before accepting
HTTP starts and before stale worktree cleanup. A recovery failure must be reported;
never treat unknown side-effect outcomes as successful or replay them blindly.

Source boot/tasks.rs:719/733 starts event and 60 s schedule loops; source also has
startup/daily retention with newest-200, age/reference guards and confined context
cleanup. Current Go has durable trigger claims and pure cadence/filter helpers,
but NO event/schedule/chat listener or full retention task. A first limited mount
must report this limitation rather than claim enabled triggers fire. Implement each
owned listener only after source assertions/tests and review: one shared event
subscription, six allowed event kinds, lag handling, no WorkflowRunUpdated recursion,
60 s schedule ticks, exact timezone/cursor generation CAS, no overlap and source
reserved input keys. Chat is a separate real channel/assistant host contract.
Startup recovery, sweep ordering and trigger tasks must share one daemon lifetime.

Proposed root shutdown: stop accepting outer HTTP; fence new workflow/trigger
admissions; cancel workflow child lifecycle to wake request/driver/approval timers;
drain handler requests; Service.Close fences admission and joins dispatcher,
watchers, drivers/active-budget monitors; join eventual trigger/sweep tasks. Only
then close Usage runtime/engine, session manager, shared bus/sockets and state.
Integrate before the existing Usage/manager cleanup in application stopRuntime;
constructor failure must unwind the workflow child before releasing borrowed hosts.
Handler.Close borrows Service and does not close it. A blocked request drain needs
actual daemon shutdown cancellation, not an unbounded wait against an open listener.
Root composition tests must prove cancel/join order and closed admissions with the
actual manager/bus/store lifetime. Existing Service.Close/New private recovery is
not a daemon process-restart or application shutdown proof.

## Next real node priorities, pending review

1. http_request: source redirect/method/body/timeout/error/output contract, actual
   shared outbound SSRF/netguard/HTTP policy, cancellation and bounded response.
   Requires its real owner and loopback fixtures explicitly authorized by root;
   no generic unrestricted net/http callback.
2. db_query and api_run: borrow actual Database Explorer/API-client services,
   saved connection ownership, secret resolution, read-only SQL rules, native
   worker/tunnel lifetime and bounded results/scripts. Native owners must freeze
   typed adapters; no ad hoc sql.Open or hand-built request replacement.
3. prepare_context and agent_prompt: actual manager + agentrun + provider registry,
   captured home, trust/sandbox/agent policy, real skill-inline/context assembly,
   Git/worktree authority and Issue context. Fixture PTY sessions first, never
   invoke installed commercial agents/user profiles for verification.
4. review_run/git_pr: actual review runtime, Git command/security/provider/secret
   host and managed summarizer. No canned review score or fabricated PR URL.
5. Product analyze/rewrite/plan/publish and approval-preview: actual Product story
   context/version/publication parser and author identity. Publication stays draft
   or confirms through source human authority; preview requires its actual owner.
6. canvas: actual scene storage + CanvasAssist host + agentrun/context, producing
   a real scene/version/event. It cannot succeed with a synthetic scene id.
7. swarm_task/channel_notify/broker_peek/self_improve/game_engine/verifier: each
   actual family owner, authorization, resource lifecycle and source assertions
   before registration. Outward sends/publish never occur merely to validate port.

Keep unsupported kinds explicit until these adapters actually execute the source
behavior. No whole-family completion claim, automated trigger claim or native Git
fixture claim follows from approval of this plan.
