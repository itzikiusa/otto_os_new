Coordinator actual follow-up: private OSStarter/readiness/cache expiry and
source-eviction negative control passed2.384s, report
reports/local/api-ssh-actual-private-owned-process-cache.log SHA256
1b0baac2c6e838ddf5dcecf3cde7eb8f513e7455d8b4b6f53a46b14e7d3976d0.
Owned fixture build/api-ssh-fixture SHA256
83b86db58aeda67762830c090433f429d12b3d30df1fc14e8ddcce001e83b9ce,
3431346bytes. This is private fixture transport/process proof, not remote SSH.
The coordinator has authored actual daemon Tunnels construction/Close binding;
its initial gate encountered the ordered cohort's missing JSON import (fixed).
The implementation/pending-status prose below is retained historical handoff,
not an assertion that current daemon composition still omits the capability.

# API SSH handoff: implemented vs pending actual process proof

The daemon saved/automation baseline is implemented in the actual host helper.
`ExecutorOptions.Tunnels` now borrows a concrete `*apiclient.Tunnels` whose
`UsesStore` validates the same selected state. `NewTunnels(parent, store,
connectionaccess, sshruntime.Options{})` creates no child. Every Acquire gates
shell access afresh before reading the profile/kind/workspace/config and before
native reuse. The API owns its600s cache policy; it reuses actual system-SSH
process/readiness/Wait ownership rather than creating another native runner.

The approved source eviction correction retains active request leases. Opening
occurs outside the cache lock; racing replacement retires cache ownership, not
active HTTP ownership. Close fences admission, cancels borrower contexts, joins
openers before taking the final cache snapshot, and waits for released native
leases. Every lease release joins its cancellation hook before native reap.
There is no arbitrary PID kill, unbounded background task, periodic cache sweep
or invented native count limit.

The HTTP settings cache independently retains source32-client cap/600s expiry.
Ordinary client cache is separate; each settings path still obtains source's
shared client first. Both retain cookie-jar ownership; SourceHTTP's90s idle and
existing typed H2/no replay behavior remain. Explicit SOCKS uses far-end domain
DNS and the source plain redirect policy, bypassing local target guard only for
that already-authorized route. Invalid proxy never selects a direct transport.

Author private evidence includes50 focused passing cases/0fail/0skip in
reports/local/apiclient-tunnel-routing-private.jsonl, SHA256
1684c65095bfe4f4bcae2a2260cba2a0bee6b8b1d1c668863c87a9f8047fc792.
That report includes real private SOCKS wire behavior and synthetic native
process lifetime boundaries, not actual system-SSH execution. The dedicated
cached-authority test separately checks user disable after first admission.
Original source APIs/tests and the existing sourcehttp retry implementation
are retained; independent review and full package gate are still required.

Root-only actual gate recipe and exact scope are in SSH_PLAN.md. The compiled
fixture must be pinned with mandatory absolute path+SHA. No actual native child
has been executed by this worker. Tagged test graph compilation and pure helper
endpoint controls passed, report apiclient-ssh-fixture-code-only.jsonl SHA256
fb18bb61706d9b13e071b49c28d67b8c1cb8278a37c903e4510ef97a091291d0.

After the actual gate, the daemon helper should own one Tunnels after its
concrete sameStore connectionaccess constructor and lend it to the existing
Executor. Stop HTTP/automation/workflow producers, then Executor, Tunnels and
confined scripts before Store/shared syntax owner. The current daemon does not
yet configure Tunnels, preserving explicit unsupported SSH until that stage.
No actual remote SSH credentials, installed profile, external provider or
original daemon proxy is part of these fixtures.

Remaining dedicated work includes exact Header/Query/Auth nested Value order
(the fresh HTTP→SQLite three-predicate RED is retained offgraph), source SSH
changed identity/dead/reopen/cancel variants, daemon binding, independent review
and root full scoped/actual/resource gates. No whole API-client parity claim.
