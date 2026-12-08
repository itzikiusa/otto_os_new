import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';

import { buildContract, classifyImport } from './contract.mjs';

const source = '/fixture/otto/ui/src';
const importer = `${source}/modules/connections/ConnectionsPage.svelte`;
const files = new Set([
  `${source}/lib/router.svelte.ts`,
  `${source}/lib/components/PageHeader.svelte`,
  `${source}/modules/database/DatabasePage.svelte`,
  `${source}/modules/threads/ThreadsPage.svelte`,
]);

test('the contract preserves all three canonical route keys and the shell entry exports', () => {
  const { routes, embeds } = buildContract;
  assert.deepEqual(Object.keys(routes), ['connections', 'database', 'brokers']);
  assert.ok(Object.values(routes).every((route) => route.export === 'default'));
  assert.deepEqual(Object.fromEntries(Object.entries(embeds).map(([key, value]) => [key, value.export])), {
    sqlResults: 'default',
    confirmSqlRun: 'confirmRun',
    dbQueryHandoff: 'dbHandoff',
    dbDashboardWidget: 'default',
    loadConnectionCommands: 'loadConnectionCommands',
  });
});

test('a compiled connector references live host state, chrome and Svelte runtime', () => {
  const classify = (specifier) => classifyImport(specifier, importer, source, (path) => files.has(path));
  assert.deepEqual(classify('../../lib/router.svelte'), {
    id: '@otto/host/lib/router.svelte.ts',
    path: `${source}/lib/router.svelte.ts`,
  });
  assert.deepEqual(classify('../../lib/components/PageHeader.svelte'), {
    id: '@otto/host/lib/components/PageHeader.svelte',
    path: `${source}/lib/components/PageHeader.svelte`,
  });
  assert.deepEqual(classify('svelte/internal/client'), { id: 'svelte/internal/client' });
  assert.equal(classify('../database/DatabasePage.svelte'), null);
  assert.throws(() => classify('../threads/ThreadsPage.svelte'), /outside Connectors/);
  assert.throws(() => classify('../../lib/missing'), /missing host module/);
});

test('the Connector snapshot builds every entry without opening an Otto checkout', async () => {
  const { buildConnectors } = await import('./build.mjs');
  const { manifest, files: artifact } = await buildConnectors();
  const snapshot = JSON.parse(readFileSync(new URL('./source-snapshot.json', import.meta.url), 'utf8'));
  const ownedFiles = readdirSync(new URL('./src/', import.meta.url), { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map(({ name, parentPath }) => join(parentPath, name));
  assert.equal(ownedFiles.length, Object.keys(manifest.source.inputs).length);
  assert.equal(manifest.source.gitHead, snapshot.revision.gitHead);
  const preferenceSource = 'modules/connections/connectionView.ts';
  const input = readFileSync(new URL(`./src/${preferenceSource}`, import.meta.url));
  const inputDigest = createHash('sha256').update(input).digest('hex');
  assert.equal(manifest.source.inputs[preferenceSource], inputDigest);
  for (const entry of Object.values(manifest.routes)) {
    assert.ok(artifact.has(entry.file));
    assert.match(String(artifact.get(entry.file)), /\bexport\b/);
  }
  assert.ok(manifest.hostModules.includes('@otto/host/lib/router.svelte.ts'));
  assert.ok(manifest.hostModules.includes('svelte/internal/client'));
  assert.equal(manifest.styles.length, 1);
  assert.ok(manifest.styles.every((file) => artifact.has(file)));
  assert.ok(artifact.has('manifest.json'));
  assert.ok(!Object.keys(manifest.source.inputs).some((input) => input.startsWith('modules/threads/')));
  assert.match(manifest.source.designInputs['app.css'], /^[a-f0-9]{64}$/);
  for (const [file, digest] of Object.entries(manifest.assets)) {
    assert.equal(createHash('sha256').update(artifact.get(file)).digest('hex'), digest, file);
  }
});

test('the checked-out Otto sources produce the same snapshot and route modules', {
  skip: !process.env.OTTO_UI_SOURCE,
}, async () => {
  const { buildConnectors } = await import('./build.mjs');
  const upstream = await buildConnectors(process.env.OTTO_UI_SOURCE);
  const standalone = await buildConnectors();
  for (const group of ['inputs', 'hostInputs', 'designInputs']) {
    const expected = upstream.manifest.source[group];
    const actual = standalone.manifest.source[group];
    assert.deepEqual(Object.keys(actual), Object.keys(expected), group);
    for (const [file, hash] of Object.entries(expected)) {
      assert.equal(actual[file], hash, `refresh ${file} before comparing artifacts`);
    }
  }
  assert.deepEqual(upstream.manifest.hostModules, standalone.manifest.hostModules);
  for (const [file, digest] of Object.entries(upstream.manifest.assets)) {
    assert.equal(standalone.manifest.assets[file], digest, file);
  }
});
