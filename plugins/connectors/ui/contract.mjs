import { statSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';

/** Each route module exports the existing Svelte component as its default. */
export const buildContract = {
  routes: {
    connections: { file: 'connections.mjs', export: 'default', source: 'modules/connections/ConnectionsPage.svelte' },
    database: { file: 'database.mjs', export: 'default', source: 'modules/database/DatabasePage.svelte' },
    brokers: { file: 'brokers.mjs', export: 'default', source: 'modules/brokers/BrokersPage.svelte' },
  },
  embeds: {
    sqlResults: { file: 'sql-results.mjs', export: 'default', source: 'modules/database/ResultsGrid.svelte' },
    confirmSqlRun: { file: 'confirm-sql-run.mjs', export: 'confirmRun', source: 'modules/database/destructive-gate.ts' },
    dbQueryHandoff: { file: 'db-query-handoff.mjs', export: 'dbHandoff', source: 'modules/database/handoff.svelte.ts' },
    dbDashboardWidget: { file: 'db-dashboard-widget.mjs', export: 'default', source: 'modules/database/WidgetCard.svelte' },
    loadConnectionCommands: { file: 'connection-commands.mjs', export: 'loadConnectionCommands', source: 'modules/connections/paletteCommands.ts' },
  },
};

export function isConnectorSource(relativePath) {
  return /^modules\/(connections|database|brokers)\//.test(relativePath);
}

/** Bundle owned sources and hand host modules back to the running shell. */
export function classifyImport(specifier, importer, source, exists = (path) => statSync(path, { throwIfNoEntry: false })?.isFile()) {
  if (!importer || !isConnectorSource(relative(source, importer.split('?')[0]))) return null;
  // Keep vendored asset imports in the build and skip Vite's virtual imports.
  if (specifier.startsWith('\0') || /\.(css|scss|svg|woff2?)(\?.*)?$/.test(specifier)) return null;
  if (!specifier.startsWith('.') && !isAbsolute(specifier)) return { id: specifier };

  const target = resolve(dirname(importer), specifier);
  const rel = relative(source, target);
  if (isConnectorSource(rel)) return null;
  if (!rel.startsWith('lib/')) throw new Error(`Import outside Connectors and its host interface: ${rel}`);
  const path = [target, `${target}.ts`, `${target}.svelte`, `${target}.js`, `${target}/index.ts`].find(exists);
  if (!path) throw new Error(`Connector import references a missing host module: ${rel}`);
  return { id: `@otto/host/${relative(source, path)}`, path };
}
