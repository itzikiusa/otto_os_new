# Workflow database node

`nodes_db.go` ports `otto-server/src/workflow_engine/nodes/db_query.rs` and
borrows the host's existing `*dbviewer.Service`. The service owns its real five
native drivers, access policy, credential selection, SQL parser, transport,
query cancellation and close admission. Workflows must finish before that
borrowed database service closes. No alternative database executor is installed.

The node accepts source string `connection_id` and `statement`; max_rows uses
source `Value::as_u64` with default 100, including zero and uint64 maximum.
Only statement/max_rows are forwarded. `confirm_write` always remains false,
including when a graph supplies true; the node calls source `Run`, not the
separately restricted MCP/read-only entry point. Therefore the ordinary database
service's production/read-only write confirmation rules apply. This is not a
new blanket ban on all writes to development connections. The source comment
suggesting a graph override conflicts with its actual always-false assignment;
the implementation preserves the code.

The acting identity is captured at admission using the existing shared workflow
actor logic. The database service rechecks current feature/workspace/resource
and credential authority. Output contains only source columns, rows,
rows_returned and truncated; failure returns an Upstream error prefixed
`db_query: `, without fabricated query rows.

`testdata/db-node-coverage.json` retains source hashes and the precise gate scope.
Tests-first missing API errors were observed. Private race verifies request
precedence, output projection and actual missing/closed Service behavior using
all five genuine driver factories; the syntax-worker starter is a refusal
tripwire, so these cases cannot start native code. A separate explicit-root
Redis fixture stages a real private server, actual read, readonly write refusal
and unchanged subsequent read. The coordinator actual private Redis leaf gate passed; mounted evidence is recorded below.
No application mount, full source mixed recovery assertion suite, native
resource gate or complete workflow parity is claimed here.

Coordinator executed the actual private Redis leaf fixture successfully in
1.975s (`reports/local/workflow-db-actual-private-redis.log`). Actual mounted
workflow HTTP coverage is staged separately in the daemon pending fixture;
the leaf result does not establish app composition or exact ClickHouse rows.
