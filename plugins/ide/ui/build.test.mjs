import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';

import { buildIde } from './build.mjs';
import { buildContract, classifyImport } from './contract.mjs';

const source = '/fixture/otto/ui/src';
const idePage = `${source}/modules/ide/IdePage.svelte`;
const hash = (content) => createHash('sha256').update(content).digest('hex');
const receipt = () => JSON.parse(readFileSync(new URL('./source-snapshot.json', import.meta.url), 'utf8'));

test('the route ABI preserves IDE and the old Scratches link', () => {
  assert.deepEqual(buildContract.routes, {
    ide: { file: 'ide.mjs', export: 'default', source: 'modules/ide/IdePage.svelte' },
    workbench: { file: 'workbench.mjs', export: 'default', source: 'modules/ide/ScratchesRedirect.svelte' },
  });
  assert.deepEqual(buildContract.embeds, {
    windowTitle: {
      file: 'ide-window-title.mjs',
      export: 'ideWindowTitle',
      source: 'modules/ide/store/ideWindowTitle.svelte.ts',
    },
  });
});

test('the compiled IDE shares singleton state and its named cross-app edges', () => {
  const files = new Set([
    `${source}/lib/router.svelte.ts`,
    `${source}/lib/components/CodeEditor.svelte`,
    `${source}/lib/vaultStorePort.ts`,
    `${source}/lib/dbQueryHandoff.svelte.ts`,
    `${source}/modules/vault/vault.svelte.ts`,
    `${source}/modules/canvas/d2.ts`,
  ]);
  const classify = (specifier, importer = idePage) => classifyImport(specifier, importer, source, (path) => files.has(path));
  for (const [specifier, path] of [
    ['../../lib/router.svelte', 'lib/router.svelte.ts'],
    ['../../lib/components/CodeEditor.svelte', 'lib/components/CodeEditor.svelte'],
    ['../../lib/vaultStorePort', 'lib/vaultStorePort.ts'],
    ['../../lib/dbQueryHandoff.svelte', 'lib/dbQueryHandoff.svelte.ts'],
    ['../vault/vault.svelte', 'modules/vault/vault.svelte.ts'],
    ['../canvas/d2', 'modules/canvas/d2.ts'],
  ]) {
    assert.deepEqual(classify(specifier), { id: `@otto/host/${path}`, path: `${source}/${path}` });
  }
  assert.deepEqual(classify('svelte/internal/client'), { id: 'svelte/internal/client' });
  assert.equal(classify('./IdeEditorArea.svelte'), null);
  assert.throws(() => classify('../database/handoff.svelte'), /outside IDE/);
  assert.throws(() => classify('../threads/ThreadsPage.svelte'), /outside IDE/);
  assert.throws(() => classify('../../lib/missing'), /missing host module/);
  assert.throws(() => classify('../../lib/../../outside.css'), /outside IDE/);
});

test('the standalone artifact verifies the exact source closure and emitted chunks', async () => {
  const { manifest, files } = await buildIde();
  const sourceSnapshot = receipt();
  const root = fileURLToPath(new URL('./src/', import.meta.url));
  const owned = readdirSync(root, { recursive: true, withFileTypes: true })
    .filter((item) => item.isFile())
    .map(({ name, parentPath }) => relative(root, join(parentPath, name)))
    .sort();

  assert.deepEqual(owned, Object.keys(sourceSnapshot.inputs).sort());
  assert.deepEqual(manifest.source.inputs, sourceSnapshot.inputs);
  assert.equal(manifest.source.gitHead, sourceSnapshot.revision.gitHead);
  assert.deepEqual(manifest.source.hostInputs, sourceSnapshot.hostInputs);
  for (const [name, digest] of Object.entries(sourceSnapshot.inputs)) {
    assert.equal(hash(readFileSync(join(root, name))), digest, name);
    assert.ok(name.startsWith('modules/ide/'), name);
  }
  for (const { file, export: key } of [...Object.values(manifest.routes), ...Object.values(manifest.embeds)]) {
    assert.ok(files.has(file), file);
    assert.match(String(files.get(file)), new RegExp(`\\bexport\\b.*\\b${key}\\b`, 's'), file);
  }
  assert.deepEqual(manifest.styles, ['ide-ui.css']);
  assert.ok(files.has('ide-ui.css'));
  assert.ok([...files.keys()].some((name) => name.startsWith('chunks/')), 'lazy IDE panels ship as chunks');
  for (const edge of [
    '@otto/host/lib/router.svelte.ts',
    '@otto/host/lib/components/CodeEditor.svelte',
    '@otto/host/lib/dbQueryHandoff.svelte.ts',
    '@otto/host/lib/vaultStorePort.ts',
    '@otto/host/modules/canvas/d2.ts',
    'svelte/internal/client',
  ]) {
    assert.ok(manifest.hostModules.includes(edge), edge);
  }
  for (const [name, digest] of Object.entries(manifest.assets)) {
    assert.equal(hash(files.get(name)), digest, name);
  }
});

test('the frozen host and snapshot compile to identical artifacts', {
  skip: !process.env.OTTO_UI_SOURCE,
}, async () => {
  const upstream = await buildIde(process.env.OTTO_UI_SOURCE);
  const standalone = await buildIde();
  assert.deepEqual(upstream.manifest, standalone.manifest);
  assert.deepEqual(upstream.files, standalone.files);
});
