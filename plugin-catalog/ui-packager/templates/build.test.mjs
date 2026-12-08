import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { buildPlugin } from './build.mjs';

const digest = (bytes) => createHash('sha256').update(bytes).digest('hex');

test('the local snapshot builds its canonical routes and every declared embed', async () => {
  const { manifest, files } = await buildPlugin();
  const config = JSON.parse(readFileSync(new URL('./plugin.json', import.meta.url)));
  assert.equal(manifest.plugin, config.plugin);
  assert.deepEqual(Object.keys(manifest.routes), Object.keys(config.routes));
  assert.deepEqual(Object.keys(manifest.embeds), Object.keys(config.embeds ?? {}));
  assert.ok(manifest.source.inputs && Object.keys(manifest.source.inputs).length > 0);
  for (const entry of [...Object.values(manifest.routes), ...Object.values(manifest.embeds)]) assert.ok(files.has(entry.file), entry.file);
  for (const name of manifest.styles) assert.ok(files.has(name), name);
  for (const [file, hash] of Object.entries(manifest.assets)) assert.equal(digest(files.get(file)), hash, file);
});

test('this snapshot matches the selected Otto source', { skip: !process.env.OTTO_UI_SOURCE }, async () => {
  const local = await buildPlugin();
  const source = await buildPlugin(process.env.OTTO_UI_SOURCE);
  for (const group of ['inputs', 'hostInputs', 'designInputs']) {
    const expected = source.manifest.source[group];
    const actual = local.manifest.source[group];
    assert.deepEqual(Object.keys(actual), Object.keys(expected), group);
    for (const [file, hash] of Object.entries(expected)) assert.equal(actual[file], hash, `${group}: ${file}`);
  }
  assert.equal(local.manifest.source.designSdk, source.manifest.source.designSdk, 'designSdk');
  assert.deepEqual(local.manifest.hostModules, source.manifest.hostModules);
  assert.deepEqual(local.manifest.assets, source.manifest.assets);
});
