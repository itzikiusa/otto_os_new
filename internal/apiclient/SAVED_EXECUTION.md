# Saved HTTP execution and automation checkpoint

The original discovery inventory remains `saved-source-inventory.json`;
`saved-implementation-map.json` records the subsequent implementation and
bounded evidence. Source revision is `1f2ef5417569cd885d4768c34f10deca770c4b6d`.
Readback confirmed the six implemented engine/service reference files still
match the pinned read-only reference. No original Rust daemon is proxied.

## Physical implementation

`Executor.RunSaved` uses actual saved request/environment/Keychain-reference
repositories, the existing executor's HTTP clients/cookies/guard, and the
concrete borrowed `scripts.ConfinedRunner`. There are no ad-hoc script fields.
Stored settings and GraphQL validation precede scripts. Mutated requests and
complete variable snapshots precede unsafe-method confirmation, agent-authored
new-host checks and stored-secret binding. Auth is materialized only afterward.
Post errors become saved warnings; failed post scripts do not merge variables.
The complete result is scrubbed, with correlated request history and events.
Small images are inlined without creating download-body cache entries. Agent
shape keeps the source64KiB UTF-8 cap separate from ad-hoc512KiB live replies.

The step path retains structured source failures, missing-placeholder checks,
own-request-only auth markers, declaration assertions/extractions and post test
results. Agent binding captures the original environment and established hosts
before dataset/chained/script mutation; human runs deliberately have no binding.
Typed Rust regex compile errors remain assertion failures, while a missing or
failed matcher is an infrastructure error, never a successful/false result row.

`AutomationEngine` borrows that same executor and owns admitted jobs, cancel
switches, completion notification and shutdown joining. Start snapshots requests
before returning, limits work to1000 sends/dataset1MiB, and never persists the
dataset. Each row resets initial variables; steps chain only within that row.
Correlated history is inserted before the durable step/counter append; append
failure interrupts before the next send. Source progress events, stop-on-failure,
finished report retention and50-step/end history retention use real repositories.
User cancellation records the source warning about potentially delivered sends;
owner shutdown records interrupted/unknown and never replays requests. Global
boot recovery is coordinator-owned and already calls `RecoverInterruptedRuns`
critically before Goal/Workflow producers, not duplicated by this service.

Saved/ad-hoc history retention is a lazy single owned worker, coalesced by
workspace and throttled to the source30-second interval. It reads real settings
off the response path, defaults to keep-all, and cancels/joins before Store close.

Four new HTTP action paths use actual source extractors and host metadata:
saved execute, synchronous automation run, durable automation start and cancel.
Global credential/feature policy and Path extraction precede JSON extraction;
the new actions finish JSON extraction before workspace Editor authorization.
Synchronous run uses source `Optional<Json>` behavior. All actions are POST-only.
The HTTP constructor verifies that its automation engine borrows the exact same
Executor. Without a configured engine, actions fail explicitly503. No second
HTTP/script engine is created as a fallback. Existing read/CRUD routes persist.

## Evidence and limits

The focused private race report `reports/local/apiclient-saved-steps-automation-private.jsonl`
has27PASS/0FAIL/0SKIP,4.313s. The full normal adapter package report
`reports/local/apiclienthttp-saved-automation-private.jsonl` has38PASS/0FAIL/0SKIP,
6.216s. Later focused history ownership cases passed1.763s; current combined
report/counts/hashes are recorded in the JSON map. These are actual private
SQLite/HTTP tests, not script VM or SSH-child execution by the worker.

Root-only `apiclientscripts` tests have been staged and compile-only checked.
They require an explicit owned helper path and SHA, use actual `NewConfined`,
and test pre mutation confirmations, secret retargeting, variable unset,
post rollback/tests/warnings and whole result scrubbing over private HTTP.
The finished helper and existing53/full kernel/process evidence are documented
in `scripts/ACTIVATION_PLAN.md` and `scripts/activation-evidence.json`. No Cargo
rebuild, VM/native probe or OOM repetition was performed by this implementation
worker. Root subsequently executed all four selected confined-script integration
cases successfully (2.497s, reports/local/apiclient-saved-steps-actual-confined-script.log).
This establishes those saved/step flows; it does not recertify the53-output or
61-event kernel/corpus gates.

SSH is still explicitly unsupported in this checkpoint; steps resolve this
failure before extras/scripts. No direct-network fallback occurs. Source uses
existing system-SSH SOCKS support with a distinct600s cache, connection `shell`
authorization and workspace/global visibility. The existing database cache uses
different1800s semantics and cannot simply be borrowed unchanged. The neutral
connection-authorization extraction and actual `sshruntime.OpenSOCKS` integration
are approved by the coordinator; the authority extraction is physical and its
36-case combined gate passed. Private native process proof remains root-owned.

Full script-observable object order is also pending. Headers/Query/Auth currently
enter existing map-based DTOs and `jsonText` storage, so object insertion order
can be lost before a saved pre script enumerates keys. Raw ScriptRequest header
handling inside the confined runner is ordered, but that does not repair prior
HTTP→DAO loss. Response body JWT first-eight traversal already uses existing
`orderedjson` and retains insertion/duplicate position. A focused persistence
plan must reuse that library and preserve public DTO compatibility, with a real
fresh HTTP→SQL→saved pre/post `Object.keys` regression. Accepting sorted output
or testing only manually supplied raw JSON would not establish parity.

Daemon script/engine composition, actual SSH integration, direct Go-ottod helper
dispatch, independent review, full source assertion coverage, app build/resource
and UI workflows remain separate acceptance obligations. This checkpoint is not
a complete API-client feature certificate.

Daemon checkpoint: `internal/daemon/apiclient_execution.go` now creates one actual
AutomationEngine over the HTTP/workflow Executor. An explicit host-owned worker
path enables NewConfined; a configured invalid path fails construction rather
than disabling scripts. Matcher borrows the existing syntax worker. HTTP admission
joins before AutomationEngine→Executor→confined runner cleanup. Focused host
saved send/synchronous durable run, invalid-helper and existing shutdown controls
passed4cases (2.889s); report apiclient-host-execution-corrected.jsonl. Root owns
application wiring and independent actual helper execution. SSH's separate
borrowed Tunnels and settings-client cache are tracked in SSH_PLAN.md; daemon
SSH activation is still pending the actual private OSStarter gate. Nested
Headers/Query/Auth order remains an explicitly reproduced offgraph failure in
ORDERED_VALUES_PLAN.md, with production migration deferred to the next stage.

A subsequent root full gate reproduced a real host configuration defect:
NewConfined's default raw os.TempDir inherited Darwin TMPDIR with a trailing
slash, which its deliberate explicit-path validator rejects. The API host now
supplies canonical scratch under its actual selected profile's
`tmp/api-client-scripts`, created as0700 nonsymlink components before descent.
Explicit helper/ConfinedOptions validation and SBPL remain unchanged. The root
pre-fix report is root-current-product-projects-full-scoped.log. The new local
first-attempt regression was admission-queued until after the fix, so it is
not misrepresented as a locally observed pre-fix failure. Dedicated regressions
check actual configured owner construction under trailing-slash TMPDIR and no
outside directory creation through a profile tmp symlink. No VM is executed by
these constructor fixtures; root owns actual helper validation.
