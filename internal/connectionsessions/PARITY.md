# Saved connection and resource command session adapter

Source boundaries:

- `otto-connections/src/http.rs::open_connection` and
  `service.rs::ConnectionsService::open`: the existing `connectionshttp` handler
  already performs owner-private handling, resource shell authorization, global
  workspace selection, legacy Editor/enforced Viewer tier, refreshed identity,
  disabled-account checks, governed non-root DB/custom terminal refusal, secret
  retrieval, and best-effort successful-open recency stamping.
- `otto-connections/src/builders.rs::build_command`: reused through
  `connectioncmd.BuildCommand` and `sshplan`. All seven kinds retain the original
  arguments, secret env/argv channels, jump handling and local-shell fallback.
- `otto-server/src/modules/ctx_impls.rs::PtySpawner`: this package implements the
  actual Manager bridge for saved `spawn_connection` and ad-hoc `spawn_command`.
- `modules/session_input.rs::input_user`: delayed first commands reload current
  identity and Editor+ membership, owner/admin authority, and resource grants at
  the actual input boundary; then call real HumanInput(scoped=false,user=true).

`New(daemonContext,store,actualManager,Options{Terminal,Logger})` borrows its state
and manager. `Terminal` resolves current SHELL/user SSH config through the host;
no constructor silently reads ambient native credentials. `Runtime.Open` fits
`connectionshttp.Options.Open` exactly. It is the already-authorized service
callback, not a separate HTTP endpoint. It returns real serialized Session data
only after the actual manager starts the child.

`SpawnConnection` and `SpawnCommand` are trusted host spawner seams, matching
source behavior. Their callers must already authorize the provider operation;
these methods are not public authorization endpoints. Saved sessions carry the
original connection ID and kind provider. Nil title falls back to the profile
name; explicit empty title keeps the source manager auto-numbering behavior.
Ad-hoc sessions have no connection ID and retain the supplied resource metadata.
Session-row CWD comes from the workspace; command Cwd remains exactly what the
source spec supplied. In particular nil command Cwd means inherited process
working directory, not an invented workspace override. Named-account metadata
remains handled by the actual manager's existing account pipeline.

`first_command`, including an explicitly empty value, is copied into one owned
1.5-second task. It survives cancellation of the opening HTTP caller, rechecks
current authority, and appends exactly one newline. Failure is logged without
logging the command, spec, arguments or credential; it does not turn an already
successful session open into a fake failure. `Close` refuses new work, cancels
pending timers and state-bound admitted opens, and joins all operations/tasks.
The daemon must close the Runtime before stopping the manager or borrowed store.

Tests-first undefined API RED preceded implementation. Initial focused race
passed 7.156s. Expanded actual-service checks passed:

`GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/connectionsessions ./internal/connectionshttp`

- connectionsessions: **11.439s**
- connectionshttp: **5.849s**

Tests use temporary SQLite, actual auth/resource/role repositories, actual HTTP
handler and session manager, and explicit private executable fixtures. Fixtures
named ssh/mysql/redis-cli/mongosh/clickhouse-client/psql run local shell scripts
and never contact an endpoint; they prove actual process/argument/env plumbing,
not SSH/database connectivity. The only stored credential material is explicitly
synthetic and confined to the temporary secret store; tests verify materialized
credentials do not appear in returned or persisted session metadata. Other cases
cover all seven kinds, recency, explicit empty title, bound-workspace precedence,
non-root governed DB refusal, source-allowed enforced SSH viewer opens, delayed
membership/resource/disabled-account revocation, caller cancellation, owned-state
pool blocking during Close, ad-hoc metadata, missing executable rollback, and
runtime Close without terminating its borrowed manager's processes.

Daemon constructor/route composition and complete provider connectivity remain
coordinator/provider-owned; this package does not modify daemon routes or launch
real SSH clients, user profiles, cloud tools, or native credential access in tests.
