import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { rolldown } from 'rolldown';
import { classifyStartupGraph } from './html-startup.ts';

describe('Wails post-barrier safe split groups v4 (non-recursive, zero __esm wrapper overhead)', () => {
  const root = '/fixture/ui';
  const r = (rel) => resolve(root, rel);

  const graph = new Map([
    [r('index.html'), [r('src/wailsMain.ts')]],
    [r('src/wailsMain.ts'), [
      r('src/lib/tokens.css'),
      r('src/app.css'),
      r('src/wails-titlebar.css'),
      r('src/lib/wails-continuity/preApp.ts'),
      r('src/lib/wails-continuity/bootWindow.ts'),
    ]],
    [r('src/lib/wails-continuity/bootWindow.ts'), [r('src/lib/wails-native.ts'), r('src/lib/wails-continuity/preApp.ts')]],
    [r('src/lib/wails-continuity/preApp.ts'), [
      r('src/lib/wails-continuity/indexedDB.ts'),
      r('src/lib/wails-continuity/typedPlan.ts'),
      r('src/lib/wails-continuity/ordinarySession.ts'),
    ]],
    [r('src/main.ts'), [
      r('src/App.svelte'),
      r('node_modules/svelte/src/internal/client/index.js'),
      r('node_modules/clsx/dist/clsx.mjs'),
      r('src/lib/router.svelte.ts'),
      r('src/lib/wails-native.ts'),
    ]],
    [r('src/App.svelte'), [r('src/shell/App.svelte')]],
    [r('src/shell/App.svelte'), [
      r('src/lib/components/PageHeader.svelte'),
      r('src/lib/components/LazyMount.svelte'),
      r('src/lib/keys.ts'),
      r('src/lib/stores/sidePane.svelte.ts'),
    ]],
  ]);
  const importsOf = (id) => graph.get(id) ?? [];

  it('strictly excludes every pre-barrier module (incl. wails-native.ts) from all split groups', () => {
    const cls = classifyStartupGraph({ root, wailsShell: true, includesFacades: true, importsOf });
    for (const rel of [
      'index.html', 'src/wailsMain.ts', 'src/lib/wails-continuity/preApp.ts',
      'src/lib/wails-continuity/bootWindow.ts', 'src/lib/wails-native.ts',
    ]) {
      const id = r(rel);
      assert.equal(cls.isPreBarrier(id), true);
      assert.equal(cls.includesHtml(id), false);
      assert.equal(cls.includesChrome(id), false);
    }
  });

  it('preserves clean non-Wails classification unchanged', () => {
    const cleanGraph = new Map([
      [r('index.html'), [r('src/main.ts')]],
      [r('src/main.ts'), [r('src/lib/router.svelte.ts'), r('node_modules/svelte/src/internal/client/index.js')]],
      [r('src/shell/App.svelte'), [r('src/lib/components/PageHeader.svelte')]],
    ]);
    const cls = classifyStartupGraph({ root, wailsShell: false, includesFacades: true, importsOf: (id) => cleanGraph.get(id) ?? [] });
    assert.equal(cls.isPreBarrier(r('index.html')), false);
    assert.equal(cls.includesHtml(r('src/lib/router.svelte.ts')), true);
    assert.equal(cls.includesChrome(r('src/lib/components/PageHeader.svelte')), true);
  });

  it('wires Wails-only includeDependenciesRecursively:false + preserveEntrySignatures:allow-extension WITHOUT strictExecutionOrder', () => {
    const cfg = readFileSync(fileURLToPath(new URL('../vite.config.ts', import.meta.url)), 'utf8');
    assert.ok(cfg.includes("OTTO_WAILS_SHELL === '1' ? { preserveEntrySignatures: 'allow-extension' as const } : {}"));
    assert.ok(cfg.includes("OTTO_WAILS_SHELL === '1' ? { includeDependenciesRecursively: false } : {}"));
    assert.equal(/strictExecutionOrder\s*:/.test(cfg), false, 'v4 must omit strictExecutionOrder option to avoid per-chunk __esm wrapper bloat');
    assert.ok(cfg.includes('backCloses|dialogFocus|embedGuest|external|keys|nativePane|nativePaneMenu|paneResizer'));
  });

  it('proves cycle-bearing Rolldown control has 0 barrier leaks, 0 warnings, 0 __esm wrappers, and 0 off-default modal capture', async () => {
    const memMods = {
      '/cyc/boot.js': `import { callNative } from '/cyc/wails-native.js'; import { preload } from '\0vite/preload-helper.js'; export async function boot() { if (await callNative()) return preload(() => import('/cyc/main.js')); }`,
      '/cyc/wails-native.js': `export function callNative() { return Promise.resolve(true); }`,
      '\0vite/preload-helper.js': `export function preload(fn) { return fn(); }`,
      '/cyc/main.js': `import { mount } from '/cyc/svelte.js'; import { Drawer } from '/cyc/side.js'; import { initA } from '/cyc/cycleA.js'; export function start() { return [mount(Drawer), initA(), () => import('/cyc/workbench.js')]; }`,
      '/cyc/svelte.js': `export function mount(fn) { return fn(); }`,
      '/cyc/side.js': `import { callNative } from '/cyc/wails-native.js'; import { mount } from '/cyc/svelte.js'; import { keys } from '/cyc/keys.js'; import { modal } from '/cyc/modal.js'; export function Drawer() { return [callNative(), mount, keys(), modal()]; }`,
      '/cyc/keys.js': `export function keys() { return 'keys'; }`,
      '/cyc/modal.js': `export function modal() { return 'off-default-modal'; }`,
      '/cyc/cycleA.js': `import { getB } from '/cyc/cycleB.js'; import { callNative } from '/cyc/wails-native.js'; export const tagA = 'A'; export function initA() { return getB() + ':' + callNative(); }`,
      '/cyc/cycleB.js': `import { tagA } from '/cyc/cycleA.js'; export function getB() { return 'B-' + tagA; }`,
      '/cyc/workbench.js': `import { mount } from '/cyc/svelte.js'; export default function ScratchesRedirect() { return mount(() => 'ide?scratches=1'); }`,
    };
    const plugin = {
      name: 'cyc',
      resolveId(id) { return memMods[id] ? id : null; },
      load(id) { return memMods[id] ?? null; },
    };
    const groups = [
      { name: 'svelte', priority: 20, test: /svelte\.js$/ },
      { name: 'side', priority: 15, test: /(side|keys)\.js$/ },
      { name: 'entry-lib', priority: 10, test: /cycle[AB]\.js$/ },
    ];
    const warnings = [];
    const b = await rolldown({
      input: '/cyc/boot.js',
      plugins: [plugin],
      preserveEntrySignatures: 'allow-extension',
      onwarn(w) { warnings.push(w); },
    });
    const { output } = await b.generate({
      format: 'es',
      codeSplitting: { includeDependenciesRecursively: false, groups },
    });
    await b.close();

    assert.equal(warnings.length, 0, 'must emit 0 Rolldown warnings/cycles');
    const chunks = output.filter((c) => c.type === 'chunk');
    const byFile = new Map(chunks.map((c) => [c.fileName, c]));
    const entry = chunks.find((c) => c.isEntry);
    const seen = new Set();
    const bootSources = new Set();
    const walk = (fn) => {
      if (seen.has(fn)) return;
      seen.add(fn);
      const ch = byFile.get(fn);
      if (!ch) return;
      for (const m of Object.keys(ch.modules)) bootSources.add(m);
      for (const imp of ch.imports) walk(imp);
    };
    walk(entry.fileName);

    // 0 ordinary app leaks in boot static closure
    for (const bad of ['/side.js', '/svelte.js', '/main.js', '/modal.js', '/cycleA.js', '/cycleB.js', '/keys.js']) {
      assert.equal([...bootSources].some((m) => m.endsWith(bad)), false, `boot must exclude ${bad}`);
    }
    // Explicit keys.js coalesced into side, while ungrouped modal.js is NOT captured!
    const sideChunk = chunks.find((c) => c.fileName.startsWith('side'));
    assert.ok(sideChunk, 'side chunk emitted');
    assert.equal(Object.keys(sideChunk.modules).some((m) => m.endsWith('/keys.js')), true, 'explicit keys.js coalesces into side');
    assert.equal(Object.keys(sideChunk.modules).some((m) => m.endsWith('/modal.js')), false, 'off-default modal.js must NOT be captured into side');
    // 0 __esm wrappers anywhere (including workbench chunk)
    for (const ch of chunks) {
      assert.equal(/__esm(?:Min)?\(/.test(ch.code), false, `${ch.fileName} must have 0 __esm wrappers`);
    }
  });
});
