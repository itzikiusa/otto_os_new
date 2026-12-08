import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import {
  CONTINUITY_EXPORT_ASSET_MAX_BYTES,
  CONTINUITY_EXPORT_MANIFEST_MAX_BYTES,
  CONTINUITY_EXPORT_MODULE_PATH_RE,
  CONTINUITY_EXPORT_SHA256_RE,
  CONTINUITY_EXPORT_SOURCE_KEYS,
  continuityExportAssets,
  emitContinuityExportAssets,
  verifyContinuityExportAssets,
} from './continuity-export-assets.mjs';
import {
  captureIndexedDBHistories as wailsCaptureIndexedDBHistories,
  digestIndexedDBHistories as wailsDigestIndexedDBHistories,
  validateIndexedDBHistories as wailsValidateIndexedDBHistories,
} from '../src/lib/wails-continuity/indexedDB.ts';

const UI_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const MANIFESTS_MAP = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const EXPECTED_MANIFESTS_SHA = 'a328620e42feac31fb04d1f8ac6236d4f90ca718a3f9c90f936cda1a9a5cf4f9';
const EXPECTED_BUNDLE_BUDGET_PREFIX = 'e10c5ea7';

const sha256File = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');
const sha256Buf = (buf) => createHash('sha256').update(buf).digest('hex');
const goIndexedDBDigest = (snapshotJson) =>
  sha256Buf(Buffer.from('otto-continuity-indexeddb-v1\x00' + snapshotJson, 'utf8'));

/**
 * Minimal spec-faithful mock `IDBFactory` supporting `databases()`, readonly
 * `open(name, version)`, `onupgradeneeded` abort checks, object store metadata
 * (`keyPath`, `autoIncrement`, `indexNames`), and cursor iteration.
 */
function createMockIDBFactory(specs = []) {
  const dbMap = new Map(specs.map((s) => [s.name, s]));
  const openCalls = [];
  let closedCount = 0;

  return {
    openCalls,
    get closedCount() {
      return closedCount;
    },
    async databases() {
      return specs.map((s) => ({ name: s.name, version: s.version }));
    },
    open(name, version) {
      openCalls.push({ name, version });
      const req = {
        result: null,
        transaction: null,
        onsuccess: null,
        onerror: null,
        onblocked: null,
        onupgradeneeded: null,
      };
      queueMicrotask(() => {
        const spec = dbMap.get(name);
        if (!spec || spec.triggerUpgrade) {
          let aborted = false;
          req.transaction = {
            abort() {
              aborted = true;
            },
          };
          req.result = {
            createObjectStore() {
              throw new Error('readonly exporter must never create object stores');
            },
            close() {
              closedCount++;
            },
          };
          req.onupgradeneeded?.({ oldVersion: spec ? spec.version : 0, newVersion: version });
          if (aborted) {
            req.onerror?.(new Event('error'));
            return;
          }
        }
        if (spec.forceBlocked) {
          req.onblocked?.(new Event('blocked'));
          return;
        }
        if (spec.forceOpenError) {
          req.onerror?.(new Event('error'));
          return;
        }
        const stores = spec.stores ?? [];
        const storeNames = stores.map((s) => s.name);
        const objectStoreNames = Object.assign([...storeNames], {
          contains: (n) => storeNames.includes(n),
        });
        const db = {
          name: spec.name,
          version: spec.actualVersion ?? spec.version,
          objectStoreNames,
          onversionchange: null,
          close() {
            closedCount++;
          },
          transaction(storeName, mode) {
            assert.equal(mode, 'readonly', 'exporter must open readonly transactions only');
            const storeSpec = stores.find((s) => s.name === storeName);
            if (!storeSpec) throw new Error(`missing object store ${storeName}`);
            let aborted = false;
            const tx = {
              oncomplete: null,
              onerror: null,
              onabort: null,
              abort() {
                if (aborted) return;
                aborted = true;
                queueMicrotask(() => tx.onabort?.(new Event('abort')));
              },
              objectStore(n) {
                assert.equal(n, storeName);
                const idx = storeSpec.indexNames ?? [];
                return {
                  keyPath: storeSpec.keyPath ?? null,
                  autoIncrement: storeSpec.autoIncrement ?? false,
                  indexNames: Object.assign([...idx], { contains: (k) => idx.includes(k) }),
                  openCursor() {
                    const cursorReq = { result: null, onsuccess: null };
                    const rows = [...(storeSpec.rows ?? [])];
                    let pos = 0;
                    const step = () => {
                      if (aborted) return;
                      if (pos < rows.length) {
                        const row = rows[pos++];
                        cursorReq.result = {
                          key: row.key,
                          value: row.value,
                          continue() {
                            queueMicrotask(step);
                          },
                        };
                        cursorReq.onsuccess?.(new Event('success'));
                      } else {
                        cursorReq.result = null;
                        cursorReq.onsuccess?.(new Event('success'));
                        queueMicrotask(() => {
                          if (!aborted) tx.oncomplete?.(new Event('complete'));
                        });
                      }
                    };
                    queueMicrotask(step);
                    return cursorReq;
                  },
                };
              },
            };
            return tx;
          },
        };
        req.result = db;
        req.onsuccess?.(new Event('success'));
      });
      return req;
    },
  };
}

describe('desktop-439: continuity-export asset producer, Go manifest invariants, and wire/digest parity', () => {
  it('emits deterministic continuity-export assets matching every Go native_export_assets.go invariant', async () => {
    const tmpA = realpathSync(mkdtempSync(join(tmpdir(), 'otto-d439-a-')));
    const tmpB = realpathSync(mkdtempSync(join(tmpdir(), 'otto-d439-b-')));
    try {
      // Seed a stale old-hash module in tmpA to prove clean replacement.
      const staleDir = join(tmpA, 'continuity-export', 'assets');
      const resA1 = await emitContinuityExportAssets({ uiDir: UI_ROOT, outDir: tmpA });
      writeFileSync(join(staleDir, 'native-export-' + '0'.repeat(64) + '.js'), 'stale');

      const resA = await emitContinuityExportAssets({ uiDir: UI_ROOT, outDir: tmpA });
      const resB = await emitContinuityExportAssets({ uiDir: UI_ROOT, outDir: tmpB });

      // Determinism across repeated runs and different outDirs.
      assert.equal(resA.manifestSha256, resA1.manifestSha256);
      assert.equal(resA.manifestSha256, resB.manifestSha256);
      assert.deepEqual(resA.manifest, resB.manifest);
      assert.deepEqual(readFileSync(resA.manifestPath), readFileSync(resB.manifestPath));
      assert.deepEqual(readFileSync(resA.modulePath), readFileSync(resB.modulePath));
      assert.deepEqual(readFileSync(resA.indexPath), readFileSync(resB.indexPath));

      // Exhaustive Go native_export_assets.go / native_prepare_dispatch.go assertions.
      const manifestRaw = readFileSync(resA.manifestPath);
      assert.ok(manifestRaw.byteLength > 0 && manifestRaw.byteLength <= CONTINUITY_EXPORT_MANIFEST_MAX_BYTES);
      const manifest = JSON.parse(manifestRaw.toString('utf8'));
      assert.deepEqual(Object.keys(manifest).sort(), ['files', 'module', 'source_sha256', 'version']);
      assert.equal(manifest.version, 1);

      const moduleMatch = CONTINUITY_EXPORT_MODULE_PATH_RE.exec(manifest.module);
      assert.ok(moduleMatch, `manifest.module must match Go regex: ${manifest.module}`);

      assert.equal(manifest.files.length, 2);
      assert.equal(manifest.files[0].path, manifest.module);
      assert.equal(manifest.files[0].sha256, moduleMatch[1]);
      assert.equal(manifest.files[1].path, 'index.html');

      for (const file of manifest.files) {
        assert.deepEqual(Object.keys(file).sort(), ['bytes', 'path', 'sha256']);
        assert.match(file.sha256, CONTINUITY_EXPORT_SHA256_RE);
        assert.ok(file.bytes > 0 && file.bytes <= CONTINUITY_EXPORT_ASSET_MAX_BYTES);
        const onDisk = readFileSync(join(resA.exportDir, file.path));
        assert.equal(onDisk.byteLength, file.bytes);
        assert.equal(sha256Buf(onDisk), file.sha256);
      }

      assert.deepEqual(Object.keys(manifest.source_sha256).sort(), [...CONTINUITY_EXPORT_SOURCE_KEYS].sort());
      assert.equal(
        manifest.source_sha256['ui/src/lib/continuity/nativeExportEntry.ts'],
        sha256File(join(UI_ROOT, 'src/lib/continuity/nativeExportEntry.ts')),
      );
      assert.equal(
        manifest.source_sha256['ui/src/lib/continuity/indexedDB.ts'],
        sha256File(join(UI_ROOT, 'src/lib/continuity/indexedDB.ts')),
      );

      // Verify Vite closeBundle plugin wrapper produces byte-identical output without invoking Vite,
      // and leaves dist/.vite/manifest.json completely untouched (strict-bundle-closure.mjs isolation).
      const tmpC = realpathSync(mkdtempSync(join(tmpdir(), 'otto-d439-plugin-')));
      try {
        const viteManifestDir = join(tmpC, '.vite');
        mkdirSync(viteManifestDir, { recursive: true });
        const viteManifestPath = join(viteManifestDir, 'manifest.json');
        const sentinelViteManifest = '{"index.html":{"file":"assets/index-sentinel.js","isEntry":true}}\n';
        writeFileSync(viteManifestPath, sentinelViteManifest, 'utf8');

        const plugin = continuityExportAssets();
        assert.equal(plugin.name, 'otto-continuity-export-assets');
        assert.equal(plugin.apply, 'build');
        plugin.configResolved({ root: UI_ROOT, build: { outDir: tmpC } });
        await plugin.closeBundle();
        const resC = verifyContinuityExportAssets(join(tmpC, 'continuity-export'), { uiDir: UI_ROOT });
        assert.equal(resC.manifestSha256, resA.manifestSha256);
        assert.equal(
          readFileSync(viteManifestPath, 'utf8'),
          sentinelViteManifest,
          'continuity-export must emit strictly outside dist/.vite/manifest.json',
        );
      } finally {
        rmSync(tmpC, { recursive: true, force: true });
      }
    } finally {
      rmSync(tmpA, { recursive: true, force: true });
      rmSync(tmpB, { recursive: true, force: true });
    }
  });

  it('rejects every tampered or non-conformant manifest / asset surface', async () => {
    const base = realpathSync(mkdtempSync(join(tmpdir(), 'otto-d439-neg-')));
    try {
      const clean = await emitContinuityExportAssets({ uiDir: UI_ROOT, outDir: join(base, 'clean') });

      const cloneCase = (name, mutate) => {
        const dir = join(base, name);
        cpSync(clean.exportDir, dir, { recursive: true });
        mutate(dir);
        assert.throws(() => verifyContinuityExportAssets(dir, { uiDir: UI_ROOT }), `expected rejection for ${name}`);
      };

      cloneCase('unknown-top-key', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        m.extra = true;
        writeFileSync(join(dir, 'manifest.json'), JSON.stringify(m));
      });
      cloneCase('wrong-version', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        m.version = 2;
        writeFileSync(join(dir, 'manifest.json'), JSON.stringify(m));
      });
      cloneCase('module-digest-mismatch', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        m.files[0].sha256 = 'f'.repeat(64);
        writeFileSync(join(dir, 'manifest.json'), JSON.stringify(m));
      });
      cloneCase('tampered-js-bytes', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        writeFileSync(join(dir, m.module), readFileSync(join(dir, m.module), 'utf8') + '\n// tampered\n');
      });
      cloneCase('missing-source-provenance', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        delete m.source_sha256['ui/src/lib/continuity/indexedDB.ts'];
        writeFileSync(join(dir, 'manifest.json'), JSON.stringify(m));
      });
      cloneCase('swapped-files-order', (dir) => {
        const m = JSON.parse(readFileSync(join(dir, 'manifest.json'), 'utf8'));
        m.files.reverse();
        writeFileSync(join(dir, 'manifest.json'), JSON.stringify(m));
      });
      cloneCase('stray-file', (dir) => {
        writeFileSync(join(dir, 'extra.txt'), 'unexpected');
      });

      const symlinkDir = join(base, 'symlink-export');
      symlinkSync(clean.exportDir, symlinkDir);
      assert.throws(() => verifyContinuityExportAssets(symlinkDir, { uiDir: UI_ROOT }));
    } finally {
      rmSync(base, { recursive: true, force: true });
    }
  });

  it('dynamically imports emitted native-export-<sha256>.js and proves byte-for-byte Go + wails-continuity wire & digest parity', async () => {
    const tmp = realpathSync(mkdtempSync(join(tmpdir(), 'otto-d439-exec-')));
    const prevIndexedDB = globalThis.indexedDB;
    try {
      const emitted = await emitContinuityExportAssets({ uiDir: UI_ROOT, outDir: tmp });
      const mod = await import(pathToFileURL(emitted.modulePath).href);
      assert.equal(typeof mod.captureNativeIndexedDBSnapshot, 'function');

      // 1. Fresh/empty store (`prepare` phase in native_export_darwin.m:123).
      // Unrelated DB must be ignored and absent Otto DBs must never be opened.
      const emptyFactory = createMockIDBFactory([
        { name: 'unrelated-third-party-db', version: 3, stores: [] },
      ]);
      globalThis.indexedDB = emptyFactory;
      const emptyResult = await mod.captureNativeIndexedDBSnapshot();
      assert.deepEqual(Object.keys(emptyResult).sort(), ['snapshot_json', 'version']);
      assert.equal(emptyResult.version, 1);
      assert.equal(emptyResult.snapshot_json, '{"version":1,"editor":null,"clip":null}');
      assert.equal(emptyFactory.openCalls.length, 0, 'absent Otto DBs must never be opened or created');
      assert.equal(
        await mod.digestIndexedDBHistories(JSON.parse(emptyResult.snapshot_json)),
        goIndexedDBDigest(emptyResult.snapshot_json),
      );
      assert.equal(
        await wailsDigestIndexedDBHistories(JSON.parse(emptyResult.snapshot_json)),
        goIndexedDBDigest(emptyResult.snapshot_json),
      );

      // 2. Populated editor + clip DBs with unsorted keys, Unicode, emoji, and unpaired UTF-16 surrogates.
      const editorDocA = JSON.stringify({ doc: 'hello\uD800world\u0000\u0080🚀', selection: { main: 0 } });
      const editorDocB = JSON.stringify({ doc: 'second draft' });
      const populatedFactory = createMockIDBFactory([
        {
          name: 'otto-editor-history',
          version: 2,
          stores: [
            {
              name: 'docs',
              rows: [
                { key: 'z/draft.md', value: { text: editorDocB, scrollTop: 0, at: 1700000002 } },
                { key: 'a/\uD800-draft.md', value: { text: editorDocA, scrollTop: 12.5, at: 1700000001 } },
              ],
            },
          ],
        },
        {
          name: 'otto-clip-history',
          version: 1,
          stores: [
            {
              name: 'ring',
              rows: [
                {
                  key: 'entries',
                  value: [
                    { text: '\uD800\x00\x80', source: 'E', at: 1e-7, pinned: true },
                    { text: 'plain clip', source: 'editor', at: 1700000099, pinned: false },
                  ],
                },
              ],
            },
          ],
        },
      ]);

      globalThis.indexedDB = populatedFactory;
      const exported = await mod.captureNativeIndexedDBSnapshot();
      assert.deepEqual(Object.keys(exported).sort(), ['snapshot_json', 'version']);
      assert.equal(exported.version, 1);
      assert.equal(typeof exported.snapshot_json, 'string');
      assert.equal(populatedFactory.closedCount, 2, 'both opened DB handles must be closed');

      // Pure 7-bit ASCII wire check (native_export_darwin.m:122 & indexeddb_envelope_constructor.go:22-26).
      for (let i = 0; i < exported.snapshot_json.length; i++) {
        assert.ok(
          exported.snapshot_json.charCodeAt(i) < 128,
          `non-ASCII byte at offset ${i}: ${exported.snapshot_json.charCodeAt(i)}`,
        );
      }

      // Cross-check exact canonical JSON & digest parity with wails-continuity/indexedDB.ts AND Go!
      const wailsCaptured = await wailsCaptureIndexedDBHistories(populatedFactory);
      const wailsJson = JSON.stringify(wailsCaptured);
      assert.equal(exported.snapshot_json, wailsJson);
      assert.equal(
        JSON.stringify(wailsValidateIndexedDBHistories(JSON.parse(exported.snapshot_json))),
        exported.snapshot_json,
        'snapshot_json must round-trip byte-for-byte through wails-continuity validateIndexedDBHistories (exact key order + UTF-16 sort)',
      );

      const expectedGoDigest = goIndexedDBDigest(exported.snapshot_json);
      assert.equal(await mod.digestIndexedDBHistories(JSON.parse(exported.snapshot_json)), expectedGoDigest);
      assert.equal(await wailsDigestIndexedDBHistories(JSON.parse(exported.snapshot_json)), expectedGoDigest);
      assert.deepEqual(wailsValidateIndexedDBHistories(JSON.parse(exported.snapshot_json)), JSON.parse(exported.snapshot_json));

      // Verify exact canonical key ordering at every level (version/editor/clip, key16/text16/scrollTop/at, text16/source16/at/pinned).
      const parsed = JSON.parse(exported.snapshot_json);
      assert.deepEqual(Object.keys(parsed), ['version', 'editor', 'clip']);
      assert.deepEqual(Object.keys(parsed.editor), ['version', 'rows']);
      assert.deepEqual(Object.keys(parsed.editor.rows[0]), ['key16', 'text16', 'scrollTop', 'at']);
      assert.deepEqual(Object.keys(parsed.clip), ['version', 'entries']);
      assert.deepEqual(Object.keys(parsed.clip.entries[0]), ['text16', 'source16', 'at', 'pinned']);
      assert.equal(parsed.editor.version, 2);
      assert.equal(parsed.editor.rows.length, 2);
      assert.deepEqual(parsed.editor.rows[0].key16, Array.from('a/\uD800-draft.md', (c) => c.charCodeAt(0)));
      assert.deepEqual(parsed.editor.rows[1].key16, Array.from('z/draft.md', (c) => c.charCodeAt(0)));

      // 3. Exact Go fixture vector from internal/adoption/indexeddb_envelope_constructor_test.go:11.
      const goFixtureSnapshot = '{"version":1,"editor":{"version":1,"rows":[]},"clip":{"version":1,"entries":[{"text16":[55296,0,128],"source16":[69],"at":1e-7,"pinned":true}]}}';
      const goFixtureFactory = createMockIDBFactory([
        { name: 'otto-editor-history', version: 1, stores: [{ name: 'docs', rows: [] }] },
        {
          name: 'otto-clip-history',
          version: 1,
          stores: [
            {
              name: 'ring',
              rows: [{ key: 'entries', value: [{ text: '\uD800\x00\x80', source: 'E', at: 1e-7, pinned: true }] }],
            },
          ],
        },
      ]);
      globalThis.indexedDB = goFixtureFactory;
      const goFixtureExport = await mod.captureNativeIndexedDBSnapshot();
      assert.equal(goFixtureExport.snapshot_json, goFixtureSnapshot);
      assert.equal(
        await mod.digestIndexedDBHistories(JSON.parse(goFixtureExport.snapshot_json)),
        goIndexedDBDigest(goFixtureSnapshot),
      );

      // 4. Empty clip ring produces entries: null.
      const emptyClipRing = createMockIDBFactory([
        { name: 'otto-clip-history', version: 1, stores: [{ name: 'ring', rows: [] }] },
      ]);
      globalThis.indexedDB = emptyClipRing;
      const emptyClipExport = await mod.captureNativeIndexedDBSnapshot();
      assert.equal(emptyClipExport.snapshot_json, '{"version":1,"editor":null,"clip":{"version":1,"entries":null}}');

      // 5. Fail-closed error paths.
      globalThis.indexedDB = {};
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_inventory_unavailable/);

      globalThis.indexedDB = createMockIDBFactory([
        { name: 'otto-clip-history', version: 2, stores: [{ name: 'ring', rows: [] }] },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_continuity_invalid/);

      globalThis.indexedDB = createMockIDBFactory([
        {
          name: 'otto-editor-history',
          version: 1,
          stores: [{ name: 'docs', rows: [{ key: 'bad', value: { text: 'not-json', scrollTop: 0, at: 1 } }] }],
        },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_continuity_invalid/);

      globalThis.indexedDB = createMockIDBFactory([
        {
          name: 'otto-clip-history',
          version: 1,
          stores: [{ name: 'ring', rows: [{ key: 'wrong-key', value: [] }] }],
        },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_continuity_invalid/);

      globalThis.indexedDB = createMockIDBFactory([
        {
          name: 'otto-editor-history',
          version: 1,
          stores: [{ name: 'docs', rows: [{ key: 42, value: { text: '{"doc":"x"}', scrollTop: 0, at: 1 } }] }],
        },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_read_failed/);

      globalThis.indexedDB = createMockIDBFactory([
        {
          name: 'otto-editor-history',
          version: 1,
          triggerUpgrade: true,
          stores: [{ name: 'docs', rows: [] }],
        },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_open_failed/);

      globalThis.indexedDB = createMockIDBFactory([
        {
          name: 'otto-editor-history',
          version: 1,
          stores: [{ name: 'docs', keyPath: 'id', rows: [] }],
        },
      ]);
      await assert.rejects(() => mod.captureNativeIndexedDBSnapshot(), /indexeddb_open_failed/);
    } finally {
      globalThis.indexedDB = prevIndexedDB;
      rmSync(tmp, { recursive: true, force: true });
    }
  });

  it('preserves 0/1,617 hostInputs SHA-256 regressions across all 21 a328620e manifests and leaves protected files untouched', () => {
    assert.equal(sha256File(MANIFESTS_MAP), EXPECTED_MANIFESTS_SHA);
    assert.ok(
      sha256File(join(UI_ROOT, 'scripts/bundle-budget.json')).startsWith(EXPECTED_BUNDLE_BUDGET_PREFIX),
      'bundle-budget.json must remain unchanged (e10c5ea7)',
    );

    const viteConfig = readFileSync(join(UI_ROOT, 'vite.config.ts'), 'utf8');
    assert.ok(viteConfig.includes("import { continuityExportAssets } from './scripts/continuity-export-assets.mjs'"));
    assert.ok(viteConfig.includes('continuityExportAssets()'));

    const map = JSON.parse(readFileSync(MANIFESTS_MAP, 'utf8'));
    const slugs = Object.keys(map).sort();
    assert.equal(slugs.length, 21);

    let checkedHostInputs = 0;
    const mismatches = [];
    for (const slug of slugs) {
      const manifestPath = typeof map[slug] === 'string' ? map[slug] : map[slug].path;
      const doc = JSON.parse(readFileSync(manifestPath, 'utf8'));
      for (const [spec, expectedHash] of Object.entries(doc.source?.hostInputs ?? {})) {
        if (!spec.startsWith('@otto/host/')) continue;
        checkedHostInputs++;
        const localFile = join(UI_ROOT, 'src', spec.slice('@otto/host/'.length).split('?')[0]);
        assert.ok(existsSync(localFile), `hostInput missing: ${spec}`);
        const actualHash = sha256File(localFile);
        if (actualHash !== expectedHash) {
          mismatches.push({ slug, spec, expectedHash, actualHash });
        }
      }
    }
    assert.equal(checkedHostInputs, 1617);
    assert.deepEqual(mismatches, []);
  });
});
