import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';

import { buildContract, classifyImport } from './contract.mjs';

const source = '/fixture/otto/ui/src';
const importer = `${source}/modules/git/GitPage.svelte`;
const sha256 = (value) => createHash('sha256').update(value).digest('hex');

test('the package supplies the Git route and its direct shell, Settings and Threads consumers', () => {
  assert.deepEqual(buildContract.routes, {
    git: { file: 'git.mjs', export: 'default', source: 'modules/git/GitPage.svelte' },
  });
  assert.deepEqual(Object.fromEntries(Object.entries(buildContract.embeds).map(([key, value]) => [key, value.export])), {
    gitPanel: 'default',
    gitAccounts: 'default',
    createPr: 'default',
    commitCard: 'default',
    gitPush: 'runPush',
  });
});

test('shared stores, UI, and runtime resolve to host modules without bundling another page', () => {
  const sources = new Set([
    `${source}/lib/router.svelte.ts`,
    `${source}/modules/agents/JiraIssuePicker.svelte`,
    `${source}/modules/settings/sections.ts`,
  ]);
  const classify = (specifier) => classifyImport(specifier, importer, source, (target) => sources.has(target));
  for (const [specifier, path] of [
    ['../../lib/router.svelte', 'lib/router.svelte.ts'],
    ['../agents/JiraIssuePicker.svelte', 'modules/agents/JiraIssuePicker.svelte'],
    ['../settings/sections', 'modules/settings/sections.ts'],
  ]) {
    assert.deepEqual(classify(specifier), { id: `@otto/host/${path}`, path: `${source}/${path}` });
  }
  assert.deepEqual(classify('svelte/internal/client'), { id: 'svelte/internal/client' });
  assert.equal(classify('./GraphView.svelte'), null);
  assert.equal(classify('./diff-pr.css'), null);
  assert.throws(() => classify('../threads/ThreadsPage.svelte'), /outside Git/);
  assert.throws(() => classify('../../lib/missing'), /missing host module/);
});

test('the unchanged Git routing handles Focus, PRs, review targets and branches with slashes', async () => {
  const { focusPath, parseGitRoute } = await import('./src/modules/git/gitRoute.ts');
  const { routeGraphRef, routeReviewId } = await import('./src/modules/git/deepLink.ts');
  assert.equal(focusPath(true), 'git/focus');
  assert.equal(parseGitRoute(['git', 'focus']).focus, true);
  assert.deepEqual(parseGitRoute(['git', 'repo', 'focus']), {
    focus: false, repo: 'repo', tab: null, pr: false, legacyFocus: true,
  });
  assert.deepEqual(parseGitRoute(['git', 'repo', 'pr', '42']), {
    focus: false, repo: 'repo', tab: null, pr: true, legacyFocus: false,
  });
  assert.equal(routeReviewId(['git', 'repo', 'review', 'run'], 'repo'), 'run');
  assert.equal(routeGraphRef(['git', 'repo', 'graph', 'feature', 'topic'], 'repo'), 'feature/topic');
  assert.equal(routeGraphRef(['git', 'other', 'graph', 'main'], 'repo'), null);
});

test('the snapshot independently compiles all entries and checksums every shipped module and style', async () => {
  const { buildGit } = await import('./build.mjs');
  const { manifest, files } = await buildGit();
  const snapshot = JSON.parse(readFileSync(new URL('./source-snapshot.json', import.meta.url), 'utf8'));
  const ownedFiles = readdirSync(new URL('./src/', import.meta.url), { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map(({ name, parentPath }) => join(parentPath, name));
  assert.deepEqual(manifest.source.inputs, snapshot.inputs);
  assert.equal(ownedFiles.length, Object.keys(snapshot.inputs).length);
  assert.ok(Object.keys(snapshot.inputs).every((path) => path.startsWith('modules/git/')));
  assert.equal(manifest.source.gitHead, snapshot.revision.gitHead);
  assert.match(manifest.source.designInputs['app.css'], /^[a-f0-9]{64}$/);
  assert.match(manifest.source.designInputs['lib/tokens.css'], /^[a-f0-9]{64}$/);
  for (const path of [
    'GraphView.svelte', 'DiffViewer.svelte', 'PrWorkspace.svelte', 'ConflictResolverView.svelte',
    'ReviewPanel.svelte', 'RecoveryTools.svelte', 'WipPanel.svelte', 'diff-pr.css',
  ]) {
    const input = `modules/git/${path}`;
    assert.equal(snapshot.inputs[input], sha256(readFileSync(new URL(`./src/${input}`, import.meta.url))), input);
  }
  for (const entry of [...Object.values(manifest.routes), ...Object.values(manifest.embeds)]) {
    assert.ok(files.has(entry.file), entry.file);
    assert.match(String(files.get(entry.file)), /\bexport\b/);
  }
  for (const id of [
    '@otto/host/lib/router.svelte.ts', '@otto/host/lib/stores/git.svelte.ts',
    '@otto/host/lib/diff/gitBridge.svelte.ts', '@otto/host/lib/components/PageHeader.svelte',
    '@otto/host/modules/agents/JiraIssuePicker.svelte', '@otto/host/modules/settings/sections.ts',
    'svelte/internal/client',
  ]) {
    assert.ok(manifest.hostModules.includes(id), id);
  }
  assert.equal(manifest.styles.length, 1);
  assert.ok(manifest.styles.every((file) => files.has(file)));
  assert.ok(files.has('manifest.json'));
  for (const [file, hash] of Object.entries(manifest.assets)) {
    assert.equal(sha256(files.get(file)), hash, file);
  }
});

test('the frozen Otto sources produce the same inputs and artifacts as the standalone snapshot', {
  skip: !process.env.OTTO_UI_SOURCE,
}, async () => {
  const { buildGit } = await import('./build.mjs');
  const upstream = await buildGit(process.env.OTTO_UI_SOURCE);
  const standalone = await buildGit();
  assert.deepEqual(standalone.manifest, upstream.manifest);
});
