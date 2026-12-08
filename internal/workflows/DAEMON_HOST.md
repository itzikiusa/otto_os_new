# Workflow daemon helper checkpoint

The accepted plan's helper is implemented in daemon/workflows.go. Root application
mounting remains coordinator-owned. This helper starts no automatic trigger loops,
performs no copied-row recovery and does not expose missing generator or scheduled
conversion routes. Eight runtime kinds are supported; 18 remain explicitly unsupported.

## Root integration

Call `composeWorkflows(parent, store, tokens, policy, manager, providers, bus,
usageRuntime, workflowHostOptions{Home, APIOrigin, Git, GitOptions})`. Supply the
same actual manager/provider-registry pair, selected Store, bus, policy/auth and
usageRuntime used elsewhere in boot. Home is captured absolute private HOME;
APIOrigin must validate as a bound loopback HTTP origin and exactly match Usage.
Git is the actual selected gitservice.Store. GitOptions is the hardened host's
command configuration. No provider executable is resolved or launched here.
The helper derives the protected DataDir from the actual SQLite path and refuses
a validation-only profile. It rejects missing required dependencies/live Usage.
Construction is a trusted internal composition seam: private Manager/Usage
implementation fields do not expose a general pointer-identity inspection API.
Root must supply its captured same objects, not independently reconstructed hosts.

The helper constructs matching workflow Store/Triggers/Progress wrappers, actual
workspace repo and real provider resolver. It borrows Usage's exact budget service,
which borrows its actual engine. Service uses real timers and default active cap two.
The handler uses actual workflow policy and bearer authentication, preserving token
credential provenance. `dispatchWorkflows(next, owner)` delegates only paths claimed
by the 31-method HTTP implementation and falls through generator/conversion routes.
Do not add those paths as placeholders in the application router.

`workflowhttp.Options.Home *string` is a trusted constructor-only override, cloned
on construction. Nil preserves source process-HOME expansion; root always supplies
its captured value. Changing the caller's string afterward cannot redirect `~`.
The override changes expansion only: source registered-any-workspace authority,
workspace root containment and relative/unsafe path rejection are unchanged.
No process environment is mutated by these tests.

Close the helper BEFORE borrowed Usage, manager, event bus or Store. Close fences
new HTTP admission, cancels its child lifecycle, interrupts accepted extraction via
transport read deadline/body close, joins requests, closes handler admission and
joins Service drivers/watchers/active-budget monitors. Construction unwinds Service
on later failure. Close is idempotent; it never closes borrowed host objects.
Root must wrap existing cleanup in reverse creation order and add its own actual
application lifecycle gate. The helper alone is not proof of daemon process recovery.

## Verification scope

Test-first RED: missing Options.Home; missing composeWorkflows/workflowRuntime/
workflowHostOptions/dispatchWorkflows. The first helper test accidentally used
`/workflows/generate`, which is an ordinary workflow-id path and correctly yielded
405; the test was corrected to source `/workspaces/{wid}/workflows/generate`.
No production routing behavior changed to satisfy that incorrect expectation.

Five private actual SQLite/helper race tests prove utility HTTP execution; auth and
fallthrough; preserved borrowed Usage/manager/DB after Close; pending durable run
inserted BEFORE construction remains unadmitted; real unavailable usage Engine's
fail-closed block versus warn continuation; actual human approval after managed
session API token403; and Close joining an accepted blocked JSON body plus live
parked approval driver. The Engine is intentionally unstarted: no ClickHouse/native
process or network is launched, so this does not prove real spend aggregation.

The retained logs and current hashes are in testdata/daemon-host-coverage.json.
A separate independent review reproduced Cancel bypassing Service admission: a
private Writer connection blocked Cancel while Close returned. The narrow fix uses
the existing beginAdmission lifetime/context fence. Both review regressions passed
under race; the final full workflow race is separately retained. Historical NODES
and Phase2/Phase3 packets keep their original checkpoint hashes rather than silently
rewriting evidence after this additive change.

## Native Git fixture and pending boot work

location_native_test.go is staged for coordinator-only opt-in execution:
`OTTO_WORKFLOW_GIT_NATIVE=1 GOMAXPROCS=2 dev/go test -p 2 -race ./internal/workflowhttp -run '^TestActualLinkedWorktreeLocationPreflight$' -count=1`.
Worker tests skip it BEFORE creating any command. It creates only a private local
repo/empty commit/linked worktree, with private HOME, global/system config disabled,
no prompts/remote/network, then checks actual linked common-dir recognition,
registered repo from another workspace, existing linked child, unrelated manual
root-human exception, symlink rejection for unregistered authority and missing
outside rejection. Actual Git execution/results belong to root's evidence packet.
Do not infer them from the skipped worker test.

Source boot recovery/adoption, event/chat/schedule consumers and retention remain
pending exactly as DAEMON_PLAN.md records. Product publication-preview approval is
explicitly unavailable until its actual host is provided. No scene/Product/agent/
review/database/network node succeeds via a stub in this helper.
