# Kubernetes UI

The `kubernetes` entry uses Otto's current cluster, Resources, Monitor, and Fleet route selector. It includes the resource drawer, logs, pod tools, install flow, and monitor settings. Home can reuse the resource formatting and monitoring helpers. Workspace, permissions, connection state, and the shared design system come from the host.

Run `npm ci`, `npm test`, and `npm run build`. Set `OTTO_UI_SOURCE` to the frozen Otto `ui` directory to compare compiled assets and source digests. Run `npm run refresh -- <otto-ui>` to refresh the snapshot deliberately.

The existing Go rewrite has resource normalization, kubectl transport, proxy leases, and monitor parsing candidates. Start with the paginated resource-list path and compare continuation, ETags, workload selectors, redaction, metrics fallback, and cache invalidation against current Otto. Keep cluster authorization, credential resolution, and native terminal session authority in the host. Logs, forwards, mutations, and Monitor persistence require separate runtime and rollback checks.
