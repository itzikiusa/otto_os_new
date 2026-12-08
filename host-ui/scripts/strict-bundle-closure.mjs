import { createHash } from 'node:crypto';
import { lstatSync, readFileSync, realpathSync } from 'node:fs';
import { basename, dirname, join, posix, sep } from 'node:path';
import { gzipSync } from 'node:zlib';
import ts from 'typescript';
import { checkedStylePlan, stylesForEntry } from '../src/lib/installedPluginStyles.ts';
import { packageBundleProvenance } from './package-bundle-provenance.mjs';
import { INSTALLED_PLUGIN_UI_ROUTES, requiresInstalledThreads, THREADS_UI_EMBEDS } from '../src/lib/installedPluginUiRoutes.ts';

const importMapFile = 'otto-installed-plugin-import-map.json';
const abiFile = 'assets/otto-installed-plugin-abi.json';
const viteManifestFile = '.vite/manifest.json';
const auditFile = '.vite/otto-strict-ui-audit.json';
const stub = (slug) => 'virtual:otto-required-installed-ui:' + slug;
const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex');
const gzip = (bytes) => gzipSync(bytes, { level: 9 }).length;
const parse = (bytes) => JSON.parse(bytes.toString('utf8'));
const threadEmbedSources = {
  runtimeThreadView: 'modules/threads/runtime/EmbeddedRuntimeThread.svelte',
  runtimeMentionMenu: 'modules/threads/runtime/RuntimeMentionMenu.svelte',
  ideRuntimeBridge: 'modules/threads/runtime/ideRuntimeBridge.svelte.ts',
};
const sameRecord = (a, b) => Object.keys(a).length === Object.keys(b).length
  && Object.entries(a).every(([key, value]) => Object.hasOwn(b, key) && b[key] === value);

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function readContained(root, file) {
  check(typeof file === 'string' && file.split('/').every((part) => /^[\w.-]+$/.test(part) && !['.', '..'].includes(part)), 'invalid asset path ' + file);
  const path = join(root, file);
  check(lstatSync(path).isFile() && realpathSync(path) === path, 'asset is not a regular contained file ' + file);
  return readFileSync(path);
}

function loadDeclarations(targets) {
  const routes = new Map(Object.entries(INSTALLED_PLUGIN_UI_ROUTES).flatMap(([slug, keys]) =>
    keys.map((key) => [key, slug])));
  const embeds = { api: ['api', 'apiPanel'], git: ['git', 'gitPanel'], browserV1: ['browser', 'browserV1'], browserV2: ['browser', 'browserV2'] };
  return new Map([...targets].flatMap(([target, source]) => {
    const [kind, key] = target.split(':');
    if (kind === 'page' && key === 'workbench') return [];
    if (kind === 'page' && routes.has(key)) return [[target, { source, slug: routes.get(key), kind: 'routes', key }]];
    if (kind === 'panel' && Object.hasOwn(embeds, key)) {
      const [slug, embed] = embeds[key];
      return [[target, { source, slug, kind: 'embeds', key: embed }]];
    }
    return [];
  }));
}

function threadGateProof(ui, audit) {
  if (audit?.threads !== true) return;
  function auditedSource(file) {
    const bytes = readFileSync(join(ui, 'src', file));
    check(audit.threadGateSources?.[file] === sha256(bytes), 'unbound Threads startup source ' + file);
    return bytes.toString('utf8');
  }
  function body(file, functionName, source) {
    return ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true).statements
      .find((statement) => ts.isFunctionDeclaration(statement) && statement.name?.text === functionName)
      ?.body?.getText() ?? '';
  }
  const shell = auditedSource('shell/installedThreads.ts');
  const gate = body('installedThreads.ts', 'requireInstalledThreads', shell);
  const uiSource = auditedSource('lib/installedPluginUi.ts');
  const verifier = body('installedPluginUi.ts', 'verifyInstalledPluginEmbeds', uiSource);
  const pages = auditedSource('shell/pages.svelte.ts');
  const page = body('pages.svelte.ts', 'loadPage', pages);
  const proven = /readiness \?\?= verifyInstalledPluginEmbeds\('threads', THREADS_UI_EMBEDS\)/.test(gate)
    && !/installedRuntime|requireLoadedThreads|loadInstalled|\bimport\s*\(/.test(gate)
    && /Promise\.all\(entries\.map/.test(verifier)
    && /globalThis\.fetch\(url, \{ method: 'HEAD'/.test(verifier)
    && /return reply\.ok && reply\.headers\.get\('etag'\)/.test(verifier)
    && !/loadStyle|loadInstalled|\bimport\s*\(/.test(verifier)
    && /AbortSignal\.timeout\(LOAD_TIMEOUT_MS\)/.test(verifier)
    && /if \(strictThreadsPlugin && dependent\) \{\s*await requireInstalledThreads\(\);\s*\}\s*return load\(\)/.test(page);
  const timeout = Number(uiSource.match(/const LOAD_TIMEOUT_MS = (\d+);/)?.[1]);
  return proven && Number.isSafeInteger(timeout) && timeout > 0 ? timeout : undefined;
}

/** Strict replacement accounting uses the same native closure graph and caps as the normal gate. */
export function strictBundleClosure({ ui, dist, manifestsFile, manifest, targets, base, withPanel, rightPanel, closure, sum }) {
  const failed = [];
  const replacements = new Map();
  const candidates = [];
  const compatible = [];
  const omitted = [];
  const artifactCache = new Map();
  let panelResident = withPanel;
  let rightPanelBytes;
  let threadsHead;
  let threadsTimeout;
  let deferThreads = false;
  const byFile = new Map(Object.entries(manifest).map(([key, chunk]) => [chunk.file, key]));
  const dir = realpathSync(dist);
  const selected = parse(readFileSync(manifestsFile));
  let audit;
  let scopes;
  let abi;
  let metadata;

  try {
    const importMap = readContained(dir, importMapFile);
    const abiBytes = readContained(dir, abiFile);
    ({ scopes } = parse(importMap));
    ({ plugins: abi } = parse(abiBytes));
    const index = readContained(dir, 'index.html').toString('utf8');
    const withMap = index.replace('<head>', '<head><script type="importmap" id="otto-installed-plugin-map">' + importMap.toString('utf8') + '</script>');
    metadata = { importMapStandalone: gzip(importMap), importMapHtmlDelta: gzip(withMap) - gzip(index), hostAbi: gzip(abiBytes) };
    const receipt = parse(readContained(dir, auditFile));
    const viteBytes = readContained(dir, viteManifestFile);
    check(receipt.schema === 1 && receipt.viteManifest === sha256(viteBytes) &&
      receipt.imports === sha256(importMap) && receipt.abi === sha256(abiBytes), 'emit audit does not bind the selected host build');
    const hostFiles = new Set(Object.values(manifest).map((chunk) => chunk.file).filter((file) => file.endsWith('.js')));
    for (const file of hostFiles) check(Object.hasOwn(receipt.chunks, file), 'missing emitted inventory for ' + file);
    for (const [file, chunk] of Object.entries(receipt.chunks)) {
      check(Array.isArray(chunk.modules) && chunk.modules.every((id) => typeof id === 'string') &&
        chunk.sha256 === sha256(readContained(dir, file)), 'emitted inventory digest mismatch for ' + file);
    }
    const styles = new Set(Object.values(manifest).flatMap((chunk) => chunk.css ?? []));
    for (const file of styles) check(Object.hasOwn(receipt.styles, file), 'missing emitted stylesheet ' + file);
    for (const [file, hash] of Object.entries(receipt.styles)) {
      check(hash === sha256(readContained(dir, file)), 'emitted stylesheet digest mismatch for ' + file);
    }
    audit = receipt;
  } catch (error) {
    failed.push('strict emit audit: ' + error.message);
  }

  try {
    threadsTimeout = threadGateProof(ui, audit);
    deferThreads = threadsTimeout !== undefined;
  } catch (error) {
    failed.push('strict Threads startup: ' + error.message);
  }

  function artifact(slug) {
    if (artifactCache.has(slug)) return artifactCache.get(slug);
    check(typeof selected[slug] === 'string' && abi?.[slug], 'missing selected manifest or ABI for ' + slug);
    const folder = realpathSync(dirname(selected[slug]));
    const bytes = readContained(folder, basename(selected[slug]));
    const digest = sha256(bytes);
    const pkg = parse(bytes);
    const host = abi[slug];
    const scope = scopes['/first-party-plugins/' + slug + '/'];
    check(digest === basename(folder) && pkg.schema === 1 && pkg.plugin === slug && host.schema === 1,
      'content-addressed UI manifest identity mismatch for ' + slug);
    check(!audit || audit.manifests[slug] === digest, 'selected UI manifest differs from the emitted ABI for ' + slug);
    check(scope && pkg.source.npmLockSha256 === host.npmLockSha256 && sameRecord(pkg.source.designInputs, host.designInputs)
      && pkg.hostModules.every((id) => Object.hasOwn(host.hostInputs, id) && host.hostInputs[id] === pkg.source.hostInputs[id])
      && Object.keys(scope).sort().join('\n') === [...new Set(pkg.hostModules)].sort().join('\n'),
      'incompatible host lock, design, source or import-map scope for ' + slug);
    const assets = new Map();
    for (const [file, hash] of Object.entries(pkg.assets)) {
      const asset = readContained(folder, file);
      check(sha256(asset) === hash, 'asset digest mismatch for ' + slug + '/' + file);
      assets.set(file, asset);
    }
    const stylePlan = checkedStylePlan(pkg);
    check(stylePlan !== null, 'invalid package stylesheet plan for ' + slug);
    const result = { pkg, host, scope, assets, digest, stylePlan, manifestBytes: gzip(bytes), provenance: packageBundleProvenance(pkg, assets) };
    artifactCache.set(slug, result);
    return result;
  }

  function transfer(declaration, target) {
    const { source, slug, kind, key, exported = 'default' } = declaration;
    const hostFiles = new Set();
    const packageFiles = new Map();
    const packageEntries = new Set();
    const styleCoverage = new Map();
    const origins = new Set();
    const missingOrigins = new Set();
    const manifests = new Map();
    const primary = artifact(slug);
    const strictThreads = audit?.threads ?? !manifest['src/modules/threads/ThreadsPage.svelte'];
    const strictUsage = manifest[stub('usage')]?.isDynamicEntry === true;

    function addEntry(plugin, entries, id, native, exported) {
      const label = plugin + '/' + id;
      if (packageEntries.has(label)) return;
      packageEntries.add(label);
      const { pkg, host, scope, assets, manifestBytes, provenance, stylePlan } = artifact(plugin);
      manifests.set(plugin, manifestBytes);
      const entry = pkg[entries]?.[id];
      check(entry?.source === native && entry.export === exported && entry.file.endsWith('.mjs'),
        'replacement declaration does not match ' + label + ' / ' + native);
      function addFile(file) {
        const assetLabel = plugin + '/' + file;
        if (packageFiles.has(assetLabel)) return false;
        check(assets.has(file), 'undeclared package asset ' + assetLabel);
        packageFiles.set(assetLabel, assets.get(file));
        return true;
      }
      const selection = stylePlan ? stylesForEntry(pkg, entry.file, stylePlan) : { level: 1, files: pkg.styles };
      if (selection.level > (styleCoverage.get(plugin) ?? 0)) {
        for (const file of selection.files) {
          check(file.endsWith('.css'), 'invalid package style ' + plugin + '/' + file);
          addFile(file);
        }
        styleCoverage.set(plugin, selection.level);
      }
      for (const url of host.styles) {
        check(/^\/assets\/[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.css$/.test(url), 'invalid host ABI stylesheet ' + url);
        check(!audit || Object.hasOwn(audit.styles, url.slice(1)), 'unbound host ABI stylesheet ' + url);
        hostFiles.add(url.slice(1));
      }
      function visit(file) {
        check(file.endsWith('.mjs'), 'invalid package module ' + plugin + '/' + file);
        if (!addFile(file)) return;
        if (provenance) {
          for (const source of provenance.get(file)) origins.add(source);
        } else {
          missingOrigins.add(plugin);
        }
        const parsed = ts.createSourceFile(file, assets.get(file).toString('utf8'), ts.ScriptTarget.Latest, false, ts.ScriptKind.JS);
        check(!parsed.parseDiagnostics.length, 'invalid installed JavaScript ' + plugin + '/' + file);
        for (const node of parsed.statements) {
          const specifier = node.moduleSpecifier;
          if (!(ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) || !specifier) continue;
          check(ts.isStringLiteral(specifier), 'non-literal static import in ' + plugin + '/' + file);
          const imported = specifier.text;
          if (imported.startsWith('./') || imported.startsWith('../')) {
            visit(posix.normalize(posix.join(posix.dirname(file), imported)));
            continue;
          }
          const href = Object.hasOwn(scope, imported) ? scope[imported] : '';
          const hostEntry = href.startsWith('/assets/') && byFile.get(href.slice(1));
          check(hostEntry, 'missing host facade for ' + plugin + '/' + imported);
          for (const file of closure(hostEntry)) hostFiles.add(file);
          if (imported === '@otto/host/modules/vault/vault.svelte.ts') {
            addEntry('vault', 'embeds', 'vaultStore', 'modules/vault/vault.svelte.ts', 'vault');
          }
          if (strictUsage && imported === '@otto/host/modules/usage/UsagePage.svelte') {
            addEntry('usage', 'embeds', 'usageSheet', 'modules/usage/UsagePage.svelte', 'default');
          }
        }
      }
      visit(entry.file);
    }
    if (kind === 'routes' && slug === 'home') {
      addEntry('home', 'embeds', 'homeNeedsYouLink', 'modules/home/LazyNeedsYouLink.svelte', 'default');
    }
    if (kind === 'routes' && strictThreads && !deferThreads && requiresInstalledThreads(slug)) {
      for (const [embed, exported] of Object.entries(THREADS_UI_EMBEDS)) {
        addEntry('threads', 'embeds', embed, threadEmbedSources[embed], exported);
      }
    }
    addEntry(slug, kind, key, source.slice('src/'.length), exported);
    const resident = target.startsWith('panel:') ? panelResident : base;
    const extraHost = [...hostFiles].filter((file) => !resident.has(file));
    const packageBytes = [...packageFiles.values()].reduce((total, bytes) => total + gzip(bytes), 0);
    const hostBytes = sum(extraHost);
    const manifestBytes = [...manifests.values()].reduce((total, bytes) => total + bytes, 0);
    return { digest: primary.digest, file: primary.pkg[kind][key].file, manifestBytes, packageBytes, hostBytes, gzip: packageBytes + hostBytes,
      packageEntries: [...packageEntries].sort(), packageFiles: [...packageFiles.keys()].sort(), extraHost: extraHost.sort(),
      completeHost: hostFiles, origins, missingOrigins };
  }

  if (deferThreads) {
    try {
      const { pkg, assets, digest, manifestBytes } = artifact('threads');
      const entries = Object.entries(THREADS_UI_EMBEDS).map(([key, exported]) => {
        const target = 'embed:threads/' + key;
        const { completeHost, origins, missingOrigins, ...transferBytes } = transfer({
          slug: 'threads', kind: 'embeds', source: 'src/' + threadEmbedSources[key], key, exported,
        }, target);
        return {
          key, file: transferBytes.file, etag: 'W/"sha256-' + pkg.assets[transferBytes.file] + '"',
          serverVerifiedBytes: assets.get(transferBytes.file).length,
          onDemand: transferBytes,
        };
      });
      threadsHead = { method: 'HEAD', requestsPerAttempt: entries.length, timeoutMs: threadsTimeout, responseBodyBytes: 0,
        serverVerifiedBytes: entries.reduce((total, entry) => total + entry.serverVerifiedBytes, 0),
        manifestSha256: digest, discoveryManifestGzipBytes: manifestBytes, entries };
    } catch (error) {
      // A gate is meaningful only if every deferred embed is independently valid.
      deferThreads = false;
      failed.push('strict Threads deferred embeds: ' + error.message);
    }
  }

  const kindNeedsThreads = ({ kind, slug }) => kind === 'routes' && requiresInstalledThreads(slug);
  const declarations = loadDeclarations(targets);
  for (const [target, source] of targets) {
    const declaration = declarations.get(target);
    if (manifest[source]) {
      if (declaration && selected[declaration.slug]) {
        try {
          const { completeHost, origins, missingOrigins, ...bytes } = transfer(declaration, target);
          compatible.push({ target, source, slug: declaration.slug, verifiedArtifact: !!audit, ...bytes });
        } catch (error) {
          failed.push(target + ' installed compatibility path: ' + error.message);
        }
      }
      continue;
    }
    omitted.push(target);
    if (!declaration) {
      failed.push('no known strict replacement for omitted ' + target + ' / ' + source);
      continue;
    }
    try {
      const { slug } = declaration;
      const { completeHost, origins, missingOrigins, ...bytes } = transfer(declaration, target);
      let verified = false;
      if (audit) {
        const included = Object.values(audit.chunks).some(({ modules }) => modules.some((id) => id.split('?')[0] === source));
        const replacement = slug === 'threads'
          ? audit.threads === true
          : audit.excluded[source]?.length && audit.excluded[source].every((id) => id === stub(slug))
            && manifest[stub(slug)]?.isDynamicEntry
            && audit.chunks[manifest[stub(slug)].file]?.modules.includes(stub(slug));
        check(!included && replacement, 'unbound or emitted native ' + target + ' / ' + source);
        verified = true;
        replacements.set(target, { bytes: bytes.gzip, completeHost, origins, missingOrigins });
        if (target === 'page:agents') {
          const landing = new Set([...base, ...completeHost]);
          const panel = closure(rightPanel);
          rightPanelBytes = sum([...panel].filter((file) => !landing.has(file)));
          panelResident = new Set([...landing, ...panel]);
        }
      } else {
        failed.push('unproved omission ' + target + ' / ' + source);
      }
      const preflight = kindNeedsThreads(declaration) && threadsHead
        ? { method: 'HEAD', requestsPerAttempt: threadsHead.requestsPerAttempt,
          responseBodyBytes: 0, packageDiscovery: 'threads' }
        : undefined;
      candidates.push({ target, source, slug, verified, preflight, ...bytes });
    } catch (error) {
      failed.push(target + ': ' + error.message);
    }
  }

  function lazyOnly(target, matches) {
    const replacement = replacements.get(target);
    if (!replacement) return;
    const leaked = [...new Set([...base, ...replacement.completeHost].flatMap((file) => audit.chunks[file]?.modules.filter(matches) ?? []))];
    if (leaked.length) return 'retained host static closure contains ' + leaked.join(', ');
    const owned = [...replacement.origins].filter(matches);
    if (owned.length) return 'retained package static closure contains ' + owned.join(', ');
    if (replacement.missingOrigins.size) {
      return 'installed package has no chunk-module provenance for the existing lazy-only check (' + [...replacement.missingOrigins].sort().join(', ') + ')';
    }
    return null;
  }
  return { replacements, failed, candidates, compatible, omitted, metadata, lazyOnly, rightPanelBytes, panelResident, threadsHead };
}
