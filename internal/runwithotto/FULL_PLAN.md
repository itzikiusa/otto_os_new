# Full Run With Otto port

The full source inventory is `full-source-inventory.json`:15 initial source files,
213 named functions,57 declared tests,8 direct HTTP method/path pairs. This is
an initial complete inventory of the selected Run modules, not a claim that all
cross-feature transport tests have been found or ported. Source file hashes and
original declared names stay frozen; implementation mappings are additive.

The root approved source-shaped concrete composition. The existing proof/Git
Service remains usable; the new full Runtime borrows actual shared services and
owns only its admitted stages, scheduler and cancellation tokens. A generic
stage callback would make tests easy but hide absent runtime work; it is not the
production design. A giant daemon implementation would duplicate already-owned
services and tie shutdown to unrelated state; the root composition instead
passes their actual pointers into this feature.

Neutral `internal/runwithottorepo` owns the actual models and SQLite DAO. The
existing runwithotto public names are aliases, preserving all current consumers.
Review's before-spawn launch association consumes this neutral repo, avoiding a
Review/runtime import cycle. Mechanical move proof and unchanged test hashes:
`reports/local/runwithotto-repo-mechanical-move.json`.

Implementation sequence:

1. Complete source DAO CAS/terminal protection/events/thread lookup/boot lists;
   port source request/decision/ref detection and ContextPacket/messages. Private
   SQLite/pure REDs precede production additions.
2. Source repository/source resolution: actual scoped repository/finding/story/
   test/report reads, real Issues account retry ordering and shipped Jira,
   Confluence and Git provider clients; source redaction/UTF-8 caps. Explicit
   cross-workspace repo selection follows source user Editor check. Missing
   producers are real gaps until source-equivalent implementation exists.
3. Concrete runtime stages borrow actual Orchestrator, agentrun.Service, Manager,
   shared provider resolution, GoalService/GoalLoopsRepo and Review Runtime. The
   Review owner ports exact sized branch launch and before-spawn association.
   Real CAS, inflight ownership, cancellation, proof, review wait and draft path
   are exercised using actual shared providers and coordinator-owned Git/PTY
   fixtures. No source E2E fixture success leaks into normal production.
4. Exact HTTP extraction/order/roles and guards, callbacks/netguard, channel
   decisions, Mission Control projection, notices and recovery/supervisor. Root
   owns daemon application mounting and producer shutdown ordering.

Concrete dependency seams already physical: Orchestrator.RunAgent; shared
agentrun.Service managed sessions; GoalService.Start/Stop and actual GoalLoopsRepo;
Review Runtime.RunReview/Cancel/DraftPR; Proof Service; Workgraph Service;
providerresolve.Resolver; actual Store, Users/Workspaces and SecretReader.
Source's precise sized Review launch is physical in Runtime.LaunchBranchReview,
not approximated by StartLocalReview. Every stage must preserve source error/outcome and source
limits; no nil callback may fabricate a successful stage.

Shutdown: stop incoming feature calls and scheduler admission, cancel/retire
accepted stage work, join detached provisioning/review/agent ownership, then
release borrowed runtimes; root closes Proof/Memory/shared manager/Store later.
Caller cancellation and service shutdown are distinct from the source detached
LocalWrite ownership already proven by the real cancellation fixture.

Root-only external gates remain opt-in and private. Workers may run bounded
pure/SQLite/owned HTTP tests. The concrete engine, HTTP, channels, callbacks and scheduler are now physical;
PARITY.md/runtime-evidence.json define current verified scope and remaining source
assertion/whole-feature review boundaries.
