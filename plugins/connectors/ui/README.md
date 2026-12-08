# Connectors UI

This package builds Otto’s existing Connections inventory, database and SSH workbench, SFTP browser, and Kafka views from the Svelte sources in `src/modules/`. The snapshot includes only the source files reachable from the Connectors entry points. The package can build without an Otto checkout or installed Otto app.

```sh
npm ci
npm test
npm run build
```

The build reports a content-addressed manifest path under `dist/`. The directory contains the ES module entry points, their shared and lazy chunks, and one stylesheet. Keep the complete directory together. `manifest.json` records SHA-256 checksums for every artifact and the precise source snapshot.

| Canonical host route or surface | Entry | Export |
| --- | --- | --- |
| `#/connections` | `connections.mjs` | `default`, the Svelte page |
| `#/database/<id>` | `database.mjs` | `default`, the Svelte page |
| `#/brokers/<id>` | `brokers.mjs` | `default`, the Svelte page |
| Embedded SQL results | `sql-results.mjs` | `default`, the Svelte component |
| Embedded SQL confirmation | `confirm-sql-run.mjs` | `confirmRun` |
| IDE query handoff | `db-query-handoff.mjs` | `dbHandoff`, the singleton the workbench also consumes |
| Home dashboard card | `db-dashboard-widget.mjs` | `default`, the Svelte component |
| Connection palette commands | `connection-commands.mjs` | `loadConnectionCommands` |

The host continues to own navigation, permissions, workspace selection, shared chrome, preferences, commands, notifications, and API transport. It must load the stylesheet, resolve the recorded external specifiers to the same module instances it uses internally, and render the exported component in the same Svelte runtime. This keeps existing Back and Forward, resume, phone navigation, DB and SSH tabs, and Kafka deep-link behavior with the router and stores that already provide it.

`@otto/host/lib/<path>` uses the exact path and suffix under Otto's `ui/src/lib`, for example `@otto/host/lib/router.svelte.ts` and `@otto/host/lib/components/PageHeader.svelte`. Package specifiers retain their original names, including `svelte/internal/client` and `@codemirror/language`. `hostModules` lists the exact emitted imports. The host compatibility record includes the source hashes of those modules and the shared theme styles. The current package supplies the build artifact and its loading contract. A host loader and packaged desktop and phone validation are needed to enable this artifact in Otto.

To refresh from a specific source tree, including its uncommitted Connector changes, run:

```sh
npm run refresh -- /path/to/otto/ui
OTTO_UI_SOURCE=/path/to/otto/ui npm test
```

Refresh records the source commit, branch, and per-file hashes in `source-snapshot.json`. It checks for Connector edits before replacing a snapshot file and never removes files. Review the refresh diff and the emitted import list before integrating it.
