import { createHash } from 'node:crypto';
import {
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { dirname, isAbsolute, join, posix, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { rolldown } from 'rolldown';

const DEFAULT_UI_DIR = resolve(dirname(fileURLToPath(import.meta.url)), '..');

export const CONTINUITY_EXPORT_DIR_NAME = 'continuity-export';
export const CONTINUITY_EXPORT_MANIFEST_MAX_BYTES = 65536;
export const CONTINUITY_EXPORT_ASSET_MAX_BYTES = 2 * 1024 * 1024;
export const CONTINUITY_EXPORT_SHA256_RE = /^[a-f0-9]{64}$/;
export const CONTINUITY_EXPORT_MODULE_PATH_RE = /^assets\/native-export-([a-f0-9]{64})\.js$/;

export const CONTINUITY_EXPORT_SOURCE_KEYS = Object.freeze([
  'ui/src/lib/continuity/nativeExportEntry.ts',
  'ui/src/lib/continuity/indexedDB.ts',
]);

export const CONTINUITY_EXPORT_INDEX_HTML = [
  '<!doctype html>',
  '<html lang="en">',
  '  <head>',
  '    <meta charset="utf-8" />',
  '    <title>Otto continuity export</title>',
  '  </head>',
  '  <body></body>',
  '</html>',
  '',
].join('\n');

const sha256Hex = (bytes) => createHash('sha256').update(bytes).digest('hex');

function assertCondition(cond, message) {
  if (!cond) throw new Error(message);
}

function readRegularFile(filePath, label) {
  const st = lstatSync(filePath);
  assertCondition(st.isFile() && !st.isSymbolicLink(), `${label}: regular non-symlink file required (${filePath})`);
  return readFileSync(filePath);
}

function resolveSourcePaths(uiDir) {
  const root = realpathSync(resolve(uiDir));
  const entry = join(root, 'src', 'lib', 'continuity', 'nativeExportEntry.ts');
  const indexedDb = join(root, 'src', 'lib', 'continuity', 'indexedDB.ts');
  return { root, entry, indexedDb };
}

/**
 * Deterministically bundles `ui/src/lib/continuity/nativeExportEntry.ts` and
 * `ui/src/lib/continuity/indexedDB.ts` into a single self-contained ES module
 * with zero external imports, plus `index.html` and `manifest.json` satisfying
 * every invariant enforced by `cmd/desktop/native_export_assets.go`.
 */
export async function buildContinuityExportBundle({ uiDir = DEFAULT_UI_DIR } = {}) {
  const { root, entry, indexedDb } = resolveSourcePaths(uiDir);
  const entrySourceBytes = readRegularFile(entry, 'nativeExportEntry.ts');
  const indexedDbSourceBytes = readRegularFile(indexedDb, 'indexedDB.ts');

  const entryReal = realpathSync(entry);
  const indexedDbReal = realpathSync(indexedDb);
  const allowedModules = new Set([entryReal, indexedDbReal]);

  const sourceSha256 = {
    'ui/src/lib/continuity/nativeExportEntry.ts': sha256Hex(entrySourceBytes),
    'ui/src/lib/continuity/indexedDB.ts': sha256Hex(indexedDbSourceBytes),
  };

  const warnings = [];
  const closedGraphGuard = {
    name: 'otto-continuity-export-closed-graph',
    resolveId(source, importer) {
      if (!importer) {
        const candidate = realpathSync(resolve(source));
        assertCondition(
          candidate === entryReal,
          `continuity-export: unexpected entry module ${source}`,
        );
        return candidate;
      }
      const resolved = realpathSync(resolve(dirname(importer), source));
      assertCondition(
        allowedModules.has(resolved),
        `continuity-export: import outside closed source provenance rejected (${source} from ${importer})`,
      );
      return resolved;
    },
  };

  const bundle = await rolldown({
    input: entryReal,
    cwd: root,
    plugins: [closedGraphGuard],
    onwarn(warning) {
      warnings.push(warning);
    },
  });

  let output;
  try {
    ({ output } = await bundle.generate({
      format: 'es',
      codeSplitting: false,
      minify: true,
      comments: { legal: false, annotation: false, jsdoc: false },
    }));
  } finally {
    await bundle.close();
  }

  assertCondition(
    warnings.length === 0,
    `continuity-export: bundler emitted warnings: ${warnings.map((w) => w.message).join('; ')}`,
  );
  assertCondition(
    output.length === 1 && output[0].type === 'chunk',
    `continuity-export: expected single ES module chunk, got ${output.length} outputs`,
  );

  const chunk = output[0];
  assertCondition(
    chunk.imports.length === 0 && chunk.dynamicImports.length === 0,
    'continuity-export: emitted module must be self-contained with zero static or dynamic imports',
  );
  assertCondition(
    chunk.exports.includes('captureNativeIndexedDBSnapshot'),
    'continuity-export: emitted module must export captureNativeIndexedDBSnapshot',
  );

  const bundledModules = new Set(Object.keys(chunk.modules).map((id) => realpathSync(id)));
  assertCondition(
    bundledModules.size === allowedModules.size
      && [...allowedModules].every((id) => bundledModules.has(id)),
    'continuity-export: bundled module set does not match closed two-file source provenance',
  );

  const moduleBytes = Buffer.from(chunk.code, 'utf8');
  assertCondition(
    moduleBytes.byteLength > 0 && moduleBytes.byteLength <= CONTINUITY_EXPORT_ASSET_MAX_BYTES,
    `continuity-export: module byte size out of bounds (${moduleBytes.byteLength})`,
  );

  const moduleSha256 = sha256Hex(moduleBytes);
  const modulePath = `assets/native-export-${moduleSha256}.js`;

  const indexBytes = Buffer.from(CONTINUITY_EXPORT_INDEX_HTML, 'utf8');
  assertCondition(
    indexBytes.byteLength > 0 && indexBytes.byteLength <= CONTINUITY_EXPORT_ASSET_MAX_BYTES,
    `continuity-export: index.html byte size out of bounds (${indexBytes.byteLength})`,
  );
  const indexSha256 = sha256Hex(indexBytes);

  const manifest = {
    version: 1,
    module: modulePath,
    files: [
      {
        path: modulePath,
        sha256: moduleSha256,
        bytes: moduleBytes.byteLength,
      },
      {
        path: 'index.html',
        sha256: indexSha256,
        bytes: indexBytes.byteLength,
      },
    ],
    source_sha256: sourceSha256,
  };

  const manifestBytes = Buffer.from(JSON.stringify(manifest, null, 2) + '\n', 'utf8');
  assertCondition(
    manifestBytes.byteLength > 0 && manifestBytes.byteLength <= CONTINUITY_EXPORT_MANIFEST_MAX_BYTES,
    `continuity-export: manifest.json byte size out of bounds (${manifestBytes.byteLength})`,
  );

  return {
    manifest,
    manifestBytes,
    manifestSha256: sha256Hex(manifestBytes),
    modulePath,
    moduleBytes,
    indexBytes,
  };
}

/**
 * Validates an emitted `<outDir>/continuity-export` directory against every
 * invariant enforced by `cmd/desktop/native_export_assets.go`,
 * `cmd/desktop/native_export_source.go`, `cmd/desktop/native_prepare_dispatch.go`,
 * and `cmd/desktop/native_export_darwin.m`.
 */
export function verifyContinuityExportAssets(exportDir, { uiDir } = {}) {
  assertCondition(
    typeof exportDir === 'string' && isAbsolute(exportDir),
    'native export selected assets require absolute directory',
  );
  const canonicalDir = realpathSync(exportDir);
  assertCondition(
    canonicalDir === exportDir,
    'native export selected assets require canonical directory',
  );
  const dirStat = lstatSync(exportDir);
  assertCondition(
    dirStat.isDirectory() && !dirStat.isSymbolicLink(),
    'native export directory must be a non-symlink directory',
  );

  const assetsSubdir = join(exportDir, 'assets');
  const assetsStat = lstatSync(assetsSubdir);
  assertCondition(
    assetsStat.isDirectory() && !assetsStat.isSymbolicLink(),
    'native export assets subdirectory must be a non-symlink directory',
  );

  const manifestPath = join(exportDir, 'manifest.json');
  const manifestRaw = readRegularFile(manifestPath, 'manifest.json');
  assertCondition(
    manifestRaw.byteLength > 0 && manifestRaw.byteLength <= CONTINUITY_EXPORT_MANIFEST_MAX_BYTES,
    'native export manifest size unqualified',
  );

  let manifest;
  try {
    manifest = JSON.parse(manifestRaw.toString('utf8'));
  } catch {
    throw new Error('native export manifest invalid JSON');
  }

  assertCondition(
    manifest !== null && typeof manifest === 'object' && !Array.isArray(manifest),
    'native export manifest must be a JSON object',
  );
  const topKeys = Object.keys(manifest);
  const expectedTopKeys = ['version', 'module', 'files', 'source_sha256'];
  assertCondition(
    topKeys.length === expectedTopKeys.length
      && expectedTopKeys.every((k) => Object.hasOwn(manifest, k)),
    'native export manifest has unknown or missing top-level fields',
  );

  const moduleMatch = typeof manifest.module === 'string'
    ? CONTINUITY_EXPORT_MODULE_PATH_RE.exec(manifest.module)
    : null;
  assertCondition(
    manifest.version === 1
      && moduleMatch !== null
      && Array.isArray(manifest.files)
      && manifest.files.length === 2
      && manifest.source_sha256 !== null
      && typeof manifest.source_sha256 === 'object'
      && !Array.isArray(manifest.source_sha256)
      && Object.keys(manifest.source_sha256).length === 2,
    'native export closed asset manifest required',
  );

  for (const key of CONTINUITY_EXPORT_SOURCE_KEYS) {
    assertCondition(
      Object.hasOwn(manifest.source_sha256, key)
        && typeof manifest.source_sha256[key] === 'string'
        && CONTINUITY_EXPORT_SHA256_RE.test(manifest.source_sha256[key]),
      'native export source provenance missing',
    );
  }

  if (uiDir !== undefined) {
    const { entry, indexedDb } = resolveSourcePaths(uiDir);
    assertCondition(
      manifest.source_sha256['ui/src/lib/continuity/nativeExportEntry.ts']
        === sha256Hex(readRegularFile(entry, 'nativeExportEntry.ts')),
      'native export source provenance digest mismatch for nativeExportEntry.ts',
    );
    assertCondition(
      manifest.source_sha256['ui/src/lib/continuity/indexedDB.ts']
        === sha256Hex(readRegularFile(indexedDb, 'indexedDB.ts')),
      'native export source provenance digest mismatch for indexedDB.ts',
    );
  }

  const payloads = new Map();
  for (let index = 0; index < manifest.files.length; index++) {
    const asset = manifest.files[index];
    assertCondition(
      asset !== null && typeof asset === 'object' && !Array.isArray(asset),
      'native export asset surface unqualified',
    );
    const assetKeys = Object.keys(asset);
    assertCondition(
      assetKeys.length === 3
        && Object.hasOwn(asset, 'path')
        && Object.hasOwn(asset, 'sha256')
        && Object.hasOwn(asset, 'bytes'),
      'native export asset entry has unknown or missing fields',
    );

    const expectedPath = index === 0 ? manifest.module : 'index.html';
    assertCondition(
      asset.path === expectedPath
        && typeof asset.sha256 === 'string'
        && CONTINUITY_EXPORT_SHA256_RE.test(asset.sha256)
        && typeof asset.bytes === 'number'
        && Number.isSafeInteger(asset.bytes)
        && asset.bytes > 0
        && asset.bytes <= CONTINUITY_EXPORT_ASSET_MAX_BYTES,
      'native export asset surface unqualified',
    );
    if (index === 0) {
      assertCondition(
        asset.sha256 === moduleMatch[1],
        'native export module name/digest mismatch',
      );
    }

    assertCondition(
      !isAbsolute(asset.path) && posix.normalize(asset.path) === asset.path && !asset.path.includes('..'),
      'native export asset path traversal rejected',
    );

    const fullPath = join(exportDir, asset.path);
    const payload = readRegularFile(fullPath, asset.path);
    const realFull = realpathSync(fullPath);
    assertCondition(
      realFull === fullPath && realFull.startsWith(canonicalDir + '/'),
      'native export asset escaped export directory',
    );
    assertCondition(
      payload.byteLength === asset.bytes && sha256Hex(payload) === asset.sha256,
      'native export asset bytes changed',
    );
    payloads.set(asset.path, payload);
  }

  // Verify closed directory surface: no stray files in exportDir or exportDir/assets.
  const topEntries = readdirSync(exportDir).sort();
  assertCondition(
    topEntries.length === 3
      && topEntries[0] === 'assets'
      && topEntries[1] === 'index.html'
      && topEntries[2] === 'manifest.json',
    `native export directory contains unexpected entries: ${topEntries.join(', ')}`,
  );
  const expectedModuleFile = posix.basename(manifest.module);
  const assetEntries = readdirSync(assetsSubdir).sort();
  assertCondition(
    assetEntries.length === 1 && assetEntries[0] === expectedModuleFile,
    `native export assets directory contains unexpected entries: ${assetEntries.join(', ')}`,
  );

  // Guard WKWebView closed scheme handler (`unselected_asset_request`) and silent execution.
  const html = payloads.get('index.html').toString('utf8');
  assertCondition(
    !/<(?:script|link|iframe|img|audio|video|object|embed)\b/i.test(html)
      && !/\b(?:src|href|http-equiv)\s*=/i.test(html)
      && !/(?:https?:|tauri:)/i.test(html),
    'native export index.html must be standalone HTML with zero external fetches, links, scripts, or navigations',
  );
  const jsCode = payloads.get(manifest.module).toString('utf8');
  assertCondition(
    !/^\s*import\s+/m.test(jsCode) && !/\bimport\s*\(/m.test(jsCode),
    'native export JS module must not contain static or dynamic imports',
  );
  assertCondition(
    !/\bconsole\s*\./.test(jsCode),
    'native export JS module must remain silent (no console.* calls)',
  );

  return {
    exportDir: canonicalDir,
    manifestPath,
    manifestSha256: sha256Hex(manifestRaw),
    manifest,
    modulePath: join(canonicalDir, manifest.module),
    indexPath: join(canonicalDir, 'index.html'),
  };
}

/**
 * Emits `<outDir>/continuity-export/{manifest.json,index.html,assets/native-export-<sha256>.js}`
 * deterministically and verifies every Go manifest invariant before returning.
 */
export async function emitContinuityExportAssets({
  uiDir = DEFAULT_UI_DIR,
  outDir,
} = {}) {
  assertCondition(
    typeof outDir === 'string' && outDir.length > 0,
    'emitContinuityExportAssets: outDir is required',
  );
  const resolvedOutDir = resolve(outDir);
  mkdirSync(resolvedOutDir, { recursive: true });
  const canonicalOutDir = realpathSync(resolvedOutDir);

  const built = await buildContinuityExportBundle({ uiDir });
  const exportDir = join(canonicalOutDir, CONTINUITY_EXPORT_DIR_NAME);
  const assetsSubdir = join(exportDir, 'assets');

  rmSync(exportDir, { recursive: true, force: true });
  mkdirSync(assetsSubdir, { recursive: true, mode: 0o755 });

  writeFileSync(join(exportDir, built.modulePath), built.moduleBytes, { mode: 0o644 });
  writeFileSync(join(exportDir, 'index.html'), built.indexBytes, { mode: 0o644 });
  writeFileSync(join(exportDir, 'manifest.json'), built.manifestBytes, { mode: 0o644 });

  return verifyContinuityExportAssets(exportDir, { uiDir });
}

/**
 * Vite build plugin that emits `<outDir>/continuity-export/` during `closeBundle`
 * without altering Vite's main bundle graph, `.vite/manifest.json`, or byte budgets.
 */
export function continuityExportAssets() {
  let uiDir = DEFAULT_UI_DIR;
  let outDir = resolve(DEFAULT_UI_DIR, 'dist');
  return {
    name: 'otto-continuity-export-assets',
    apply: 'build',
    configResolved(config) {
      uiDir = resolve(config.root);
      outDir = resolve(config.root, config.build.outDir);
    },
    async closeBundle() {
      await emitContinuityExportAssets({ uiDir, outDir });
    },
  };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  let outDir = resolve(DEFAULT_UI_DIR, 'dist');
  let uiDir = DEFAULT_UI_DIR;
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--out-dir' && args[i + 1]) {
      outDir = args[++i];
    } else if (args[i] === '--ui-dir' && args[i + 1]) {
      uiDir = args[++i];
    } else if (!args[i].startsWith('-')) {
      outDir = args[i];
    }
  }
  const result = await emitContinuityExportAssets({ uiDir, outDir });
  process.stdout.write(JSON.stringify({
    exportDir: result.exportDir,
    manifestSha256: result.manifestSha256,
    module: result.manifest.module,
  }) + '\n');
}
