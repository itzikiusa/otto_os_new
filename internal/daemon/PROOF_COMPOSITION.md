# Shared Memory and Proof daemon helpers

The application mount is coordinator-owned. These new helpers do not edit
`application.go`, router mounting, Git composition or Assistant composition.

## Host API and real dependencies

```go
composeMemory(parent context.Context, store *state.Store, options BootOptions) (*memoryRuntime, error)
composeProof(parent context.Context, store *state.Store, tokens *auth.Repo,
    policy authRoutePolicy, bus *events.Bus, credentials secrets.SecretStore,
    memoryOwner *memoryRuntime) (*proofRuntime, error)
dispatchProof(next http.Handler, runtime *proofRuntime) http.Handler
```

Memory owns exactly one concrete local `*memory.Service`, borrowed by both Proof
legacy export and future Assistant consumers. It verifies the real SQLite file
profile and refuses `OTTO_MIGRATION_VALIDATION_ONLY` before starting FTS work.
Source FTS warmup/reconciliation runs off the request path and is canceled/joined
on Close, followed by the service's bounded access-accounting writer. Store is
borrowed. No alternate DAO/index/profile is created.

BootOptions.Environment is captured by value (nil captures host environment).
Nonblank OTTO_MEMORY_REMOTE_URL and source-active OTTO_MEMORY_VAULT_DIR fail
honestly because those modes remain unimplemented. Per the source branch, a
present empty remote URL suppresses vault activation; no unsupported mode is
silently replaced by local storage. Environment tokens and paths are not emitted
in error messages. No host home/compiler/library grants are needed or added.

Proof constructs the actual Service, LegacyService and proofhttp handler using
that same Store/Memory, the real event bus and secret reader. Media uses the
source `owned profile/proof-media` directory, derived from PRAGMA database_list.
Immutable auth.Repo/GrantsRepo UsesStore checks mechanically reject foreign
repositories, preserving existing cache/invalidator wrappers. The Memory owner
must still be open. Constructors never mint tokens or replace secrets/auth with
permissive callbacks.

`githttp.BindProofHost` returns the exact actual Proof service pointer. Root can
pass `proofRuntime.prHost` into Git, whose borrowed ProviderBinding forwards the
same pointer to Workflow. Generic PR admission preserves source cached status,
ignored workspace argument, unknown/read-error allow behavior and explicit
unproven override audit. This is not the separate RunWithOtto live-proof flow.

## HTTP and source policy

All27 physical source method/path pairs are delegated to the real Proof handler,
including two legacy Review export paths. Unknown paths fall through to `next`;
wrong methods on known paths retain actual 405 handling. No library or future
Memory endpoints are fabricated.

Authentication preserves actual managed/MCP/share/effective-user context, stamps
request root-withholding authority and applies MCP restriction, managed read-only,
share/OTP and then exact source feature grants before body extraction. No Proof
route is invented as credential-class Admin/Secret. Feature policy preserves:

- ProofPack list/detail/repository-config uses GET alone for View; HEAD requires
  Edit even though central managed read-only sees HEAD as a read.
- Summary, artifact content/blob, snapshots and report are fixed View, including
  implicit HEAD.
- Archive requires ProofPack Admin. Evidence and other mutations require Edit.
- Legacy Review proof-pack/export uses Git, GET View and other methods Edit.

The real handler independently enforces owning workspace roles, scoped assembly
cwd and person-only verification commands. The source human-root cwd shortcut is
preserved; agent identities cannot manufacture that shortcut. Existing JSON,
media25MiB/envelope40MiB caps, query extraction, snapshots and strong validators
remain in the real leaf; see `internal/proof/PARITY.md` for their actual tests.

## Owned maintenance and shutdown

Proof owns HTTP admission and its cancellation/body callbacks plus source media
maintenance: initial90s delay, legacy inline migration batches8 with200ms yields,
unreferenced-file GC with1h minimum age, repeat24h. Production uses real timers;
the clock seam is private to the loop test, not a request or BootOptions control.
Each pass uses actual repository migration/hash/read-back/SQLite updates and GC,
never a successful placeholder. Close cancels and joins the worker and every
admitted HTTP/body callback before borrowed state/events can be closed.

Root shutdown order must stop all borrowers/producers (Git/Workflows, Review,
Automation, Assistant and incoming HTTP), then Proof.Close, then Memory.Close,
then Store/events/secrets owners. Proof.Close does not close shared Memory,
Store, Bus or secrets; a private test saves actual Memory after Proof closes.

## Evidence and remaining integration

Tests-first transcripts are retained in
`reports/local/proof-memory-daemon-helper-red.md`. The first eight-case actual
private helper gate passed4.207s (0fail/skip):
`reports/local/proof-memory-daemon-helper-private-race.jsonl`, SHA256
`60704df48db1dd0a6093da29d4ca5e8f4de531761136cb5cfd8ec69651f9ddc8`.

The combined maintenance run then exposed a real intermittent cancellation gap:
`reports/local/proof-memory-daemon-helper-maintenance-private-race.jsonl` records
a one-second warmup Close failure. Initial FTS DDL bypassed Store.WithWrite and
could occupy SQLite's second writer connection in its busy handler. The same
DDL now enters through cancellable owned admission, preserving SQL semantics;
the unchanged one-second test passed three consecutive scoped checks. This
failed report is retained, not overwritten or relabeled green.

Actual foreign-auth and foreign-grants constructor REDs are retained in
`reports/local/proof-host-foreign-repositories-red.log`; missing immutable API
RED in `reports/local/proof-repository-ownership-api-red.log`. Cache/wrapper
identity tests passed auth1.657s/access1.634s. Final scoped regressions:

```text
./dev/go test -race -p 2 -tags sqlite_fts5 -json ./internal/daemon -run '^(TestSharedMemoryHost|TestProofHost)'
exit0; 12 pass events (10 top-level cases + 2 foreign-ownership subcases),
0 fail, 0 skip; 4.370 s
```

`reports/local/proof-memory-daemon-helper-complete-private-race.jsonl`, SHA256
`d2e2e4d0403fbbbff40dc5dc17601759bc7a018873f04b666ae1a08107208d40`.
Actual ownership/FTS regressions also passed: auth29 (9.394s), access16 (3.061s),
Memory12 (3.614s), total57/0/0 in
`reports/local/proof-memory-ownership-warmup-regression.jsonl`, SHA256
`972bfadc7dddf7b3d58f643a8e0b5beb66d6586b3ef08b217ed884be8f2a65d6`.

An additional real HEAD rejection-body RED is retained in
`reports/local/proof-host-head-query-red.log`. The owner now strips implicit HEAD
bodies through an unwrapping writer while preserving status/headers and the
original transport for cancellation. Existing source HEAD feature rungs remain
unchanged; malformed-query HEAD returns400 with no body.

The root-only `proof_mount_pending` tagged fixture records the actual application's
pre-mount404 state. It was compile-verified with no tests executed (1.992s);
coordinator execution is pending. Root replaces that pre-mount assertion with
actual mounted behavior after independent review. No mounted-app success is
claimed here. The four source RunWithOtto provisioning/live-proof cases now map to
coordinator-executed tests in `internal/runwithotto`; its full engine/HTTP and
independent feature review remain pending. Memory remote/vault, full Memory HTTP/update/graph/merge/import and
whole-app resource acceptance are also unclaimed.

Independent review reproduced two further defects with unchanged predicates:
invalid UTF-8 Path IDs returned404 instead of source400, and Close could not
interrupt a supported response writer blocked on Write. The fixes retain source
middleware ordering (authorization/policy precede path decoding), render Axum's
UTF-8 rejection, and set both original read and write deadlines on cancellation.
The original controller is captured before HEAD/body wrappers.

Post-fix actual checks: `reports/local/proof-http-independent-fixes-regression.jsonl`
SHA256 `cc4bab5408f184e190bb7c938d4df6ae89af41ffdfd161c70f354371c52b0aeb`
contains22/0/0 proofhttp cases (5.386s); helper/review report
`reports/local/proof-memory-independent-fixes-helper-race.jsonl` SHA256
`a8ae23e07d97fc05fe8cbc3f4df8bf1c6d3243bc29c1557ccfe483ac48618653`
contains14/0/0 cases (5.546s). Reviewer inventory_backend independently replayed
both unchanged regressions with ownership/warmup/maintenance/lifecycle controls,
exit0 daemon5.272s (`/tmp/otto-proof-memory-grpc-independent-postfix.log`).
These establish the asserted helper boundaries, not mounted-app acceptance.
