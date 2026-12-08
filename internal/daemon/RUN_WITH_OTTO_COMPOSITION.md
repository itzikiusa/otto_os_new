# Run With Otto daemon helper

`run_with_otto.go` and `run_with_otto_http.go` provide concrete composition without
editing application mounting. Construction creates one Run Service/Sources/Runtime
and provider resolver over the selected Store. It borrows the existing database
turns and Orchestrator, actual Review and Goal services, usage budgets, Proof,
Issues client pool, notices, channel transports, secrets, Manager and event bus.
Graph must be the same existing `transcripts.graph` (validated Store+bus identity),
not another graph service. Manager and turns identity are checked. No recovery,
agent execution, scheduler or credential fetch occurs during construction.

```
composeRunWithOtto(parent, store, tokens, policy, manager, providers, bus,
    runHostOptions{Database, Proof, Issues, Usage, Review, Automation,
        Graph: transcripts.graph, Secrets, Transports: automation.transports,
        GitOptions}) (*runRuntime, error)
runOwner.Start(ctx) error
runOwner.PublicHandler(channelsOwner.publicBridge) (http.Handler, error)
dispatchRunWithOtto(next, runOwner) http.Handler
runOwner.Close()
```

`Start` is serialized/idempotent, refuses migration-validation copies and runs
actual critical `RecoverInterrupted` before starting the existing immediate/30s
supervisor. A failed/cancelled recovery leaves HTTP unavailable and no supervisor.
The helper returns cancellation even when the borrowed Runtime's cancellation
callback wins the database-wait race against the helper's startup callback.
The application must finish this startup before starting Channels reception or
other borrowers that can launch Run work. Source global noncritical recovery
ordering remains the application's responsibility; helper tests do not certify
all three whole-boot source cases.

Channels composition uses `channelsHostOptions{Run: runOwner.runtime}`. Construct
its real public bridge afterward, then create `runOwner.PublicHandler` with that
bridge and mount exactly `/api/v1/webhooks/{workspace_id}/run`; non-POST methods
reach the leaf's405. A nil bridge is genuine onboarding state, with source503
only after raw body/key/JSON checks. This factory breaks the Run-trigger/Bridge
construction cycle without a mutable root-ID callback. A foreign-store bridge is
rejected. The receiving Bridge has the Run hook; the source public Bridge does
not. Public Run webhook uses shared channel key authorization, not Otto bearer
middleware; do not wrap it in protected route authentication.

Protected eight route bindings are dispatched by the actual Run leaf matcher.
Unknown paths fall through and unsupported methods retain405 before auth. Actual
Bearer authentication precedes scratch-workspace empty404 and feature policy.
MCPOnly denies first; human-only approval denies before managed readonly/share
checks. Ordinary cancel/open-pr are not invented Admin or human-only routes.
Source readonly writes deny; scoped/OTP share tokens deny; feature grants use
actual effective user and the global RunWithOtto feature. Workspace list GET is
View but automatic HEAD is Edit, while flat get/events/detect are always View.
The leaf then enforces workspace role, source extractor order and IDOR lookup.
Agent ordinary writes receive the existing request credential/root-withheld
context; no arbitrary identity or publication override is accepted. Open-pr
continues through actual live Proof/revision/provider and workspace gates.

Close fences/cancels/joins startup and accepted HTTP including authentication
responses, interrupting the original body and supported writer read/write
deadlines. Both cancellation callbacks are joined. It then closes the source
supervisor, actual Run Runtime (recorded Review/Goal/session cleanup) and Service
(detached provision work). Borrowed owners remain live. Root teardown must stop
Channels reception and any other Run producers before Run, and close Run before
Review/Automation, turns/Manager, budgets/Issues, Proof/Memory and Store. No global
unrelated child scan/stop is used.

Private tests in `run_with_otto_test.go` exercise real concrete borrowers and
SQLite/auth/grants, source route/method/scratch/HEAD differences, true managed/MCP/
share credentials, source approval ordering, borrowed owner survival, critical
recovery read cancellation, accepted Body.Read and original401 writer shutdown.
The fixture deliberately cannot launch a CLI. Reports and hashes are recorded in
`internal/runwithotto/runtime-evidence.json`. Root-owned actual complete managed
pipeline evidence is separate (`runwithotto-actual-complete-pipeline-source-events.log`,
PASS7.790s). No daemon application mount, UI or resource certificate follows from
the helper gate.
