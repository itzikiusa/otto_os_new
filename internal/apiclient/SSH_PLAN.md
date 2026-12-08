# Saved/ad-hoc API SSH integration plan

Source: pinned `otto-apiclient/src/engine/tunnel.rs`, `client.rs`,
`send.rs`, and server `routes/api_client/ctx.rs`; connection authority comes from
`otto-connections/src/service.rs315` and `access.rs`. No tunnel process has been
executed by this worker. Current requests still fail explicitly when SSH is set.

## Actual dependencies and proposed neutral authority

`sshruntime.OpenSOCKS(ctx, sshplan.TunnelConfig, sshruntime.Options{})` already
owns system-SSH readiness, sole Wait, kill and reap. Reuse it without another
SSH implementation. `dbviewer/tunnels.go` uses a1800s database resource cache;
API source uses600s, so the database cache policy cannot simply be adopted.

Existing `connectionshttp.sharedPolicy.Authorize` already implements source
connection access exactly, but an API engine should not import an HTTP adapter.
Proposed NEW neutral `connectionaccess.Service` owns the same actual Store and
repositories; `Enforced`, `Check(ctx,Connection,actorID,operation)` and
`AuthorizeByID` extract this existing algorithm. `connectionshttp` delegates
its existing authorization method to the concrete leaf, retaining all current
policy tests. API uses that same concrete service, never a successful callback.
The coordinator approved this extraction. The concrete leaf and narrow HTTP delegation are physical; the combined authority/HTTP private race suite passed36cases with no failures or skips (reports/local/connectionaccess-extraction-private.jsonl).

Exact order: Get connection for authorization; legacy mode returns immediately;
enforced mode reloads actor, denies disabled, requires Connections:view, checks
workspace membership, requires discover or hides404, then checks `shell`.
After authorization, resolve the connection again as source ctx does; missing
read becomes `SSH tunnel connection not found`. Check SSH kind before checking
workspace/global visibility. Global profiles are allowed; a different nonnil
workspace returns `SSH tunnel connection belongs to another workspace`.
No new Connections feature requirement is added to source legacy mode.

Parse exact `host` and `user` nonempty strings; port missing/null/empty string
means22; number must be a u64 fitting u16; string uses Rust u16 parsing semantics;
wrong types/range fail with named source errors. Preserve identity_file exactly
when it is a nonempty string. Then use existing sshplan/native validation.
Do not substitute connection passwords or read Keychain for SSH authentication:
source relies on system ssh/agent/config/identity_file.

## Cache/lifetime and source distinction requiring review

API source has a daemon-global600s-on-access cache keyed literal
`host|port|user|identity`, without workspace/actor in its key. Every request still
re-authorizes its connection before cache reuse. Dead/idle entries are evicted
on access; no periodic expiry task or invented count cap is added. Native opens
occur outside the lock. Racing opens replace the cached entry as source does.

Source returns only a SOCKS URL, not an Arc lease to each HTTP send. Consequently
cache eviction/replacement can kill the previously cached child even while an
older HTTP request is active. A database-style retained native lease would
change that edge behavior. The coordinator explicitly approved retained active
leases as an intentional lifecycle correction:600s expiry still gives new
requests a fresh child, while an admitted HTTP request retains its old native
lease until response cleanup. This is not byte-for-byte preservation of the
source eviction race. Admission/Close must own
and join all opens and cached children before borrowed Store closes, without
PID-based late kill or global unrelated-process scans.

Proposed concrete API cache/service borrows `connectionaccess.Service`, actual
connection repo and existing sshruntime; ExecutorOptions borrows that one cache.
Saved requests resolve at their source location after auth/snapshot; steps
resolve before extras/scripts and carry the resolved route into the same send
primitive without a second authorization/open. Ad-hoc/workflow sends share that
same resolver. Cancellation while opening is joined by the existing runtime;
an established cached tunnel is not tied to the opening request's context.

## HTTP and proxy behavior

Source explicitly treats an authorized tunnel as far-end routing: it bypasses
local target DNS/SSRF checking and dials SOCKS5H; it does not require workspace
allow_local. Do not run local ResolveChecked on bastion-only hostnames. Use an
owned standard HTTP transport configured with the explicit SOCKS URL and the
existing `sourcehttp` connection factory/pinned typed H2 transport. No raw
guarded transport escapes. Keep verified TLS default, explicit opt-out,
source plain redirect policy and existing cookie-jar scope.

Proxy parse/build errors must fail instead of falling back direct. The source
settings-client key includes actual proxy, no_redirect, no_verify and local
policy; settings clients expire after600s and are bounded32 by oldest last-use.
That32 bound is distinct from the source unbounded per-origin idle connection
count and must not be applied to ordinary shared HTTP connection concurrency.
Current Go executor client key does not include proxy and does not distinguish
the settings-client source cache; the integration must address that split,
not attach a proxy to an already cached direct client. Existing cached cookie
leases and source90s HTTP idle /600s client expiry remain intact.

## Tests before activation

Ordinary private SQLite tests: legacy/enforced `shell` access, disabled/missing
actor, feature/discover hiding, workspace/global visibility and kind/error order;
foreign Store authority rejected before any process. Pure parser tests retain
port types/ranges/defaults/+prefix and whitespace behavior. Source invalid proxy
test keeps all three predicates: build error mentions SSH tunnel; send error
mentions SSH tunnel; absent proxy/default settings selects shared client.

Private network tests with a real controlled SOCKS peer: unresolved bastion-only
hostname reaches SOCKS as a domain (no local DNS), HTTP/TLS/redirect/cookie
behavior stays on that route, invalid/dead proxy never hits a direct marker
listener, actual target delivery counts preserve the selected no-replay/H2
transport gates. Cache tests use private clock/owned process seams to prove600s
on-access expiry and the explicitly chosen active retirement edge.

Root-only native process gate uses the real `sshruntime.OSStarter` under a fresh
private PATH, containing a fixed owned test SSH executable. The child emits the
real supported readiness line and serves SOCKS to an owned private HTTP peer;
it never contacts an SSH server/provider/profile. Mandatory child SHA/argv and
positive SOCKS delivery observations distinguish actual native lifetime proof
from a fake successful tunnel adapter. Prove reuse, changed identity, cancellation
during open, dead child recreation, Close kill/join and no request sent for a
foreign workspace/denied actor. Root compiles/executes this bounded fixture;
worker stages code and compile/pure tests only. No installed SSH login,
production profile, actual remote service or Cargo build is needed.

## Implemented checkpoint and root-only gate

The parser/authority/native-cache owner and borrowed Executor routing are now
physical. `http_clients.go` retains the ordinary cache separately from32 settings
clients. Both expire after600s on access; both retain source cookie-jar ownership.
Source prepare_request creates its shared client even when settings select a
custom client: an additional observed RED (32settings/0shared) now retains the
one shared client before selecting the custom one. Invalid proxies never fall
back. `sendRouted` uses the existing sourcehttp pool and pinned typed HTTP2 retry
implementation; local/private targets and remote-domain SOCKS routing do not
weaken the ordinary guarded path. Steps resolve once before extras/scripts;
saved and ad-hoc sends resolve at their source send/history location.

Private focused reports (author verification, independent review pending):

- connectionaccess-extraction-private.jsonl:36passes/0fail/0skip, unchanged
  connectionshttp assertions plus neutral authority fixture.
- apiclient-tunnel-config-authority-green.jsonl:21passes/0fail/0skip.
- apiclient-tunnels-private-green.jsonl:22passes/0fail/0skip, source600s cache
  and synthetic native-process lifetime boundary. This is not actual SSH.
- apiclient-http-proxy-source-corrected.jsonl:33passes/0fail/0skip; real private
  SOCKS peer sees target domain, malformed proxy fails,32 settings cache, original
  HTTP cookie/cancel/Executor controls retained.
- apiclient-tunnel-routing-private.jsonl:50passes/0fail/0skip, saved/step controls
  included, foreign Store rejected, SSH resolution before step extras/scripts.

`support/api-ssh-fixture` is code-only test tooling. It accepts source `ssh -D`
argv and serves only SOCKS domain requests for `.invalid` names to one explicitly
configured127.0.0.1 private peer; it never runs SSH or resolves an external name.
The root-only `apiclientssh` test requires an absolute artifact path and exact
SHA256, copies its bytes as private `ssh`, uses fresh HOME/PATH, real OSStarter,
actual runtime readiness and soleWait, real SOCKS/HTTP and SQLite authority.
It exercises expiry while a response body is active. The separate negative
control closes that exact native owner as source eviction does and must observe
an interrupted send. Neither is an actual remote SSH/login claim.

Coordinator recipe (not executed by this worker):

```sh
./dev/go build -p 2 -o /ABS/OWNED/api-ssh-fixture ./support/api-ssh-fixture
# Record the artifact SHA256 and use it literally in the following environment.
OTTO_API_SSH_FIXTURE_BINARY=/ABS/OWNED/api-ssh-fixture \
OTTO_API_SSH_FIXTURE_SHA256=EXACT_OWNED_ARTIFACT_SHA256 \
./dev/go test -race -p 2 -tags apiclientssh ./internal/apiclient \
  -run '^TestActualAPISSHCacheRetainsHTTPAndSourceEvictionNegativeControl$' \
  -count=1 -timeout 30s
```

Daemon tunnel activation remains pending that actual gate and host lifecycle
binding. Normal composition currently retains an explicit unsupported error for
SSH rather than choosing a direct client. Actual remote SSH, broader response/
streaming/export cases, resource measurements and independent parity review are
not certified by these focused results.
