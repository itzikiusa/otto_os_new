# Improve concrete HTTP / runtime handoff

Pinned source is `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`.
`testdata/http-contract.json` records source hashes and the physical ten explicit
methods across nine templates (four GETs also accept HEAD). These routes are
not yet mounted in the daemon. This handoff does not certify live CLI/provider,
provider processes, daemon activation, or full source parity.

Construct one `NewEngine(parent, EngineOptions{Feedback, Roots})` from the actual
constructed `*FeedbackService` and captured transcript environment. Reuse the
same feedback service supplied to Review when composing both. Its producer must
be `NewRealProposalProducer` against the existing shared Orchestrator; do not
construct another runner, turn service, manager, secret authority or Store.
The feedback service borrows Store/events/home/library/producer and has no Close.
Review still owns and joins its independent `LearnReviewFeedback` calls.

`NewHTTP(HTTPOptions{Engine, Resolve, Guard})` returns an `http.Handler` that also
implements `Handles(*http.Request) bool`. The matcher recognizes source paths
including unsupported methods, letting the handler return the source 405/Allow.
Resolve must return actual authenticated `auth.Context`. Guard is the trusted
central host credential boundary, not a successful placeholder callback:

- MCP-only is refused by the leaf before Guard.
- The leaf stamps Agent/RootWithheld, including scoped credentials.
- Guard enforces human-only Admin class on config PUT and the structural
  approve/reject/rollback actions, then actual managed/MCP read-only policy.
- The leaf refuses share/OTP scope, checks the actual SelfImprovement grant,
  then performs source extractor and workspace-role ordering.

GET requires feature View. Config PUT requires feature Admin, all other writes
feature Edit. Workspace roles are Viewer for reads, Admin for config PUT, Editor
for run/evolve/manual decisions. PUT's typed JSON extraction precedes its handler
workspace Admin check. Edits query extraction precedes workspace Viewer. Run and
edit details first resolve their actual row, then authorize that row's workspace.
Manual actions/run/evolve are bodyless and ignore malformed body bytes.

The Update request excludes scheduler timestamps. Required enabled/cadence/
lookback/allowlist/autonomy and optional providers/live_evolve use the shared
source schema; empty providers becomes Claude. Config saves atomically re-anchor
only when enabled or cadence changes, using last-run time or now. A completed
workspace run merges only scheduler timestamps into the latest settings and
recomputes next time from the latest cadence. No source u32 duration wraps.

Run/evolve return actual durable run IDs. The task is admitted synchronously
before handing it to a goroutine; Engine.Close cannot miss the accepted worker.
The background operation belongs to Engine lifetime after response, independent
of request cancellation. Close fences/cancels/joins accepted calls, queued work
and owned SQL settlement/lease retirement. A private barrier verifies this.
Evolve uses source Running/Working/Idle status checks. The actual source handler
has no separate archived check despite comments saying archived is refused;
this port preserves that behavior. The separate explicit live-watcher predicate preserves its actual archive/kind/provider opt-in rules; it is deliberately different from this HTTP handler.

The HTTP leaf owns no server/database/request registry. The host must fence new
HTTP work and interrupt/join accepted body reads and response writes through the
original writer before Engine.Close, then close Review/Engine before their
borrowed Orchestrator/Turns/Bus/Store. Do not pass a canceled caller lifetime into
accepted background tasks or close borrowed services from this leaf.

Test-first missing APIs are retained in `/tmp/otto-improve-http-api-red.log` and
`/tmp/otto-improve-async-config-api-red.log`. The full compile-ready virtual
snapshot passed 13.974s before atomic promotion. Production Improve/Review build
then passed; promoted full private race passed Improve **13.212s**, sourceform
**1.130s** in `/tmp/otto-improve-http-promoted-full-race.log`. Tests use real private
SQLite/auth tokens/grants/roles and owned files with typed producer fixtures;
no provider process was launched. Scope/Guard observation uses explicitly
injected auth-context variants atop authenticated users, not real share/MCP
transport proof. Affected unchanged Review feedback consumer tests passed
**2.376s**, `/tmp/otto-review-improve-shared-loop-consumer-race.log`.

The normal production snapshot is frozen for independent review. The complete
63-group source ledger keeps partial/pending groups explicit; HTTP has source
handler anchors rather than invented original tests (the source HTTP file has
no named tests). No whole-feature score or full-parity claim is made.


Design and supervisor additions are physical after source API REDs and a
promoted full race pass (Improve16.319s/workspaces5.144s/sourceform1.233s).
`StartScheduler(BackgroundOptions{})` and `StartLiveEvolver(BackgroundOptions{})`
use real source timers. Their handles expose `Shutdown()` and `Wait(ctx)`; shut
them down before Engine.Close, then join Engine before borrowed authorities.
Constructing Engine starts neither. Source boot's OTTO_SELF_IMPROVE off flag
suppresses these background activations and the channel hook, not HTTP routes.
The engine must be the same concrete object supplied to Workflow and Design;
Review borrows its same FeedbackService rather than another producer.

## Actual daemon helper (application wiring belongs to coordinator)

`daemon.composeImprove(parent, store, tokens, policy, bus, reviewOwner, roots)`
now constructs the actual engine and HTTP leaf using `reviewOwner.feedback` —
the exact object already supplied to the actual Review runtime. It rejects
foreign Store/token/policy/event/feedback identity and validation-only profiles;
there is no producer fallback. `dispatchImprove(next, owner)` dispatches the ten
source bindings and method mismatches. Root should retain that owner and supply
its `.engine` to the existing Workflow/Design consumers.

Call `.StartBackground()` only after recovery and only when the captured source
OTTO_SELF_IMPROVE setting permits scheduled/live work. It is idempotent; a partial
activation error retains any started handle and still requires owner.Close.
HTTP stays mounted when the environment disables background improvement. Owner
Close must run before Review and the borrowed Orchestrator/Turns/Bus/Store. It
fences requests, cancels actual original-writer read/write deadlines and Body.Close,
joins those cancellation callbacks and admitted handlers, then cancels/joins the
engine and supervisor handles. It never closes its borrowed feedback service.

Missing helper APIs and retained feedback field first failed in
`/tmp/otto-improve-host-api-red.log`. Expanded virtual private race passed
**6.529s**; actual daemon production build succeeded, then promoted new Improve
and unchanged Review host/independent host regressions passed **6.058s** in
`/tmp/otto-improve-host-and-review-promoted.log`. Tests include actual private
auth tokens/state/roles/grants, thirty share/OTP/MCP route checks, managed read-only
precedence, inactive constructors, exact shared feedback identity, validation
profile rejection, borrowed-state liveness and 250ms body/write join controls.
No app mount, user profile, actual provider process or native execution is claimed.

The physical Engine also implements the actual channels.InteractionImprover
signature `EvolveInteraction(context.Context,string)*string`; pass that same
`.engine` to the existing Mirror hook only when the source environment enables
improvement. It uses the source workspace.enabled gate and is quiet for failed
or no-change runs. Four original source notification groups and actual private
SQL/evidence dedup behavior are retained. No separate channel engine is needed.

At boot, call `.engine.FailOrphanedRuns(ctx)` explicitly once in recovery before
listening / StartBackground. Constructors never sweep other live owners' rows.
All63 original improve/repository groups plus4 channel-glue groups now have
literal physical test mappings. Final promoted private race:
Improve20.609s/workspaces6.274s/sourceform1.241s; unchanged affected Review
consumer2.474s. Actual daemon/core build passed. These results do not certify
commercial CLI/provider execution; application mount is still coordinator-owned.
