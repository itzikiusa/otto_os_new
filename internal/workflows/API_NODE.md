# Actual API-client workflow adapter checkpoint

api_run uses a borrowed concrete apiclient.Executor, not another HTTP engine.
ServiceOptions.API is optional for limited hosts: nil yields an explicit
unsupported/actual-executor-unavailable error. A configured executor must share the
actual event bus. daemon/workflows.go passes workflowHostOptions.API through;
root application supplies the one executor shared with API-client HTTP.

The adapter normalizes the exact source workflow_api_request.rs request shape:
missing method defaults GET; object headers keep only string values as rows;
body is JSON encoded unless explicit body_mode allows a raw string; missing/null
body is empty and defaults mode none. It then uses the shared
serdejson.ParseContentValue with the complete ExecuteApiReq schema/field sequence.
No local JSON scanner or error formatter is introduced. Pure tests retain the
source legacy/explicit body cases plus unsigned/null errors. These are source-grounded
cases, not a newly captured Rust differential oracle or full DTO certification.

Source run/identity.rs chooses starter, then graph-version/trigger changer, then
creator. The actual selected-state repositories resolve it once at driver admission;
a missing account uses source's synthetic non-root Workflow identity. Actual editor
membership is checked before engine execution. The synthetic identity grants no
privilege. API automation metadata sets Agent=true and source via=workflow, keeping
history attribution, secret binding and inability to self-confirm a new host.
The cached identity remains stable across later run-row edits during a delay.

Actual private executor/SQLite/files/peer tests cover environment substitution,
legacy JSON/body/headers, non-2xx409 as normal output, persisted workflow history,
editor refusal before any send, stored-secret new-host refusal even with
confirm_new_host=true, no saved-secret echo in workflow logs, full512KiB inline
body/truncated flag/warning and Service.Close cancel/join without closing the
borrowed executor. Fixture-only saved workspace allow_local=true enables the
allocated private peer through the API client's actual source policy. No production
allow-local default changes. Synthetic secrets use a private file store; no user
Keychain, remote provider or installed CLI is read or executed.

A real600KiB peer exposed an existing Executor mismatch: live agent replies were
cut to64KiB, while source engine/execute.rs483–496 only scrubs/clears base64 and
send.rs caps display at512KiB. Backend/API owner fixed that exact branch after a
retained RED; history's source64KiB cap remains. This adapter did not replace its
source-correct assertion or edit the executor owner's files.

Final leaf race passed: workflows18.320s, workflowhttp7.130s,
providerresolve1.428s,127 passing events. Log api-node-race.jsonl SHA256
7d331a75b6050d1a9a48ff41aed0baf28efbc7c95bcfd074ebf772a3964a9d01.
The new exact borrowed-executor/foreign-event-bus helper test separately passed
race1.976s. Its first expectation guessed 'shutting down'; actual new host lifecycle
error is exported ErrExecutorClosed, now asserted exactly. The stronger borrowing
leaf assertion uses errors.Is against that exported error.

The final combined daemon selection did NOT execute: dev/go failed with
'otto go-cache: database or disk is full; GOCACHEPROG exited pre-Close with2 pending
requests'. Its JSON file is empty, not passing evidence. Further Go commands were
paused and coordinator notified; no cache deletion/bypass/retry was attempted.
After coordinator cache metadata repair and Go release, that exact selected
mounted/helper race gate passed in3.605s with15passing events, SHA256
b73f9270268790f50adab03f0b3dff5318ae6d3ffc1e8618eebd54d65712edbc.
This verifies actual helper borrowing and existing application mount, not the
future root application shared-API pointer until root supplies it.

The deliberate unsupported fixture now selects source-valid broker_peek with
required cluster_id/topic so enabling api_run cannot make that negative check
perform a request or cease testing unsupported behavior. Recovery still treats
HTTP/API side effects as non-resumable; existing source recovery cases are intact.

With a real configured executor there are ten execution kinds; a host without it
still has nine and an explicit api_run dependency error. Root's actual application
mount/proof is separately required before claiming ten mounted kinds. Sixteen
other families, automatic triggers, Product approval preview and source/UI/E2E
assertion certification remain pending. Source inventories remain immutable.
