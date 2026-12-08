import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { compile } from 'svelte/compiler';

const UI_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const STATIC_IMPORT_RE = /(?:import|export)\s+(?:type\s+)?(?:[\s\S]*?\s+from\s+)?['"]([^'"]+)['"]/g;

function resolveLocalImport(fromFile, spec) {
  if (!spec.startsWith('.')) return null;
  const base = resolve(dirname(fromFile), spec);
  for (const candidate of [
    base,
    `${base}.ts`,
    `${base}.svelte.ts`,
    `${base}.js`,
    `${base}.svelte`,
    join(base, 'index.ts'),
    join(base, 'index.js'),
  ]) {
    if (existsSync(candidate) && statSync(candidate).isFile()) return candidate;
  }
  return null;
}

function collectStaticGraph(entryRel) {
  const visited = new Set();
  const stack = [resolve(UI_ROOT, entryRel)];
  while (stack.length > 0) {
    const cur = stack.pop();
    if (visited.has(cur)) continue;
    visited.add(cur);
    const text = readFileSync(cur, 'utf8');
    for (const m of text.matchAll(STATIC_IMPORT_RE)) {
      const full = m[0];
      if (full.startsWith('import type ') || full.startsWith('export type ')) continue;
      const target = resolveLocalImport(cur, m[1]);
      if (target && !visited.has(target)) stack.push(target);
    }
  }
  return visited;
}

describe('desktop-433: RightPanel lazy browser/nativeBrowser static boundary & Svelte 5 compile check', () => {
  it('excludes the entire browser/nativeBrowser store stack (6,185 B gz / 47.6 KB raw) from RightPanel static closure', () => {
    const graph = collectStaticGraph('src/shell/RightPanel.svelte');
    const forbidden = [
      'src/lib/stores/browser.svelte.ts',
      'src/lib/stores/browserLive.svelte.ts',
      'src/lib/nativeBrowser.ts',
      'src/lib/api/browser.ts',
      'src/lib/api/browserLive.ts',
    ];
    for (const rel of forbidden) {
      assert.equal(
        graph.has(resolve(UI_ROOT, rel)),
        false,
        `RightPanel.svelte must not statically reach ${rel}`,
      );
    }
    assert.equal(
      graph.has(resolve(UI_ROOT, 'src/lib/lazyModule.ts')),
      true,
      'RightPanel.svelte observes the browser store via lazyModule',
    );
  });

  it('keeps lazyModule zero-import and strictly outside the Wails pre-barrier startup closure', () => {
    const lazySrc = readFileSync(resolve(UI_ROOT, 'src/lib/lazyModule.ts'), 'utf8');
    assert.equal(/^\s*import\s+/m.test(lazySrc), false, 'lazyModule.ts must stay zero-import');

    if (existsSync(resolve(UI_ROOT, 'src/wailsMain.ts'))) {
      const preBarrier = collectStaticGraph('src/wailsMain.ts');
      assert.equal(
        preBarrier.has(resolve(UI_ROOT, 'src/lib/lazyModule.ts')),
        false,
        'lazyModule.ts must stay post-barrier (not in wailsMain.ts static closure)',
      );
      assert.equal(
        preBarrier.has(resolve(UI_ROOT, 'src/shell/RightPanel.svelte')),
        false,
        'RightPanel.svelte must stay post-barrier',
      );
    }
  });

  it('compiles RightPanel.svelte cleanly under Svelte 5 with zero static browser/nativeBrowser imports', () => {
    const src = readFileSync(resolve(UI_ROOT, 'src/shell/RightPanel.svelte'), 'utf8');
    const compiled = compile(src, {
      filename: 'src/shell/RightPanel.svelte',
      generate: 'client',
    });
    assert.ok(compiled.js.code.length > 0, 'compiled JS emitted');
    const staticImports = [...compiled.js.code.matchAll(/^\s*import\s+[\s\S]*?from\s+['"]([^'"]+)['"]/gm)].map((m) => m[1]);
    for (const bad of ['stores/browser.svelte', 'stores/browserLive.svelte', 'nativeBrowser', 'api/browser']) {
      assert.equal(
        staticImports.some((spec) => spec.includes(bad)),
        false,
        `compiled RightPanel static imports must not include ${bad}: ${staticImports.join(', ')}`,
      );
    }
    assert.equal(
      staticImports.some((spec) => spec.includes('lazyModule')),
      true,
      'compiled RightPanel imports lazyModule',
    );
  });
});
