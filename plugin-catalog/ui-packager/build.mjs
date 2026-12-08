import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { basename, dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { bundleProvenance, provenanceFile } from './bundle-provenance.mjs';
import { classifyImport, readContract } from './contract.mjs';

const packageDir = dirname(fileURLToPath(import.meta.url));
const sourceDir = join(packageDir, 'src');
const contract = readContract(JSON.parse(readFileSync(join(packageDir, 'plugin.json'), 'utf8')));
const { plugin, routes, embeds } = contract;
const receiptPath = join(packageDir, 'source-snapshot.json');
const sourceDigest = (content) => createHash('sha256').update(content).digest('hex');
const sorted = (entries) => Object.fromEntries([...entries].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
const json = (value) => `${JSON.stringify(value, null, 2)}\n`;
const hostId = (relativePath) => `@otto/host/${relativePath}`;
const designPaths = ['app.css', 'lib/tokens.css'];
const designSdkVersion = 1;

function isDesignProvenance(inputs) {
  return inputs !== null && typeof inputs === 'object' && !Array.isArray(inputs)
    && Object.keys(inputs).length === designPaths.length
    && designPaths.every((path) => typeof inputs[path] === 'string' && /^[a-f0-9]{64}$/.test(inputs[path]));
}

function readDesignSdk(root) {
  const path = join(root, 'src/lib/design-sdk.json');
  const stat = lstatSync(path, { throwIfNoEntry: false });
  if (!stat) return undefined;
  if (!stat.isFile() || realpathSync(path) !== path) throw new Error('Design SDK descriptor must be a real file');
  const descriptor = JSON.parse(readFileSync(path, 'utf8'));
  if (descriptor?.version !== designSdkVersion) throw new Error('Unsupported design SDK version');
  if (Object.keys(descriptor).length !== 2 || !isDesignProvenance(descriptor.legacyDesignInputs)) {
    throw new Error('Invalid design SDK legacy design inputs');
  }
  return descriptor.version;
}

function ottoRevision(root) {
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim();
  const designSdk = readDesignSdk(root);
  const design = designPaths.map((path) => [path, sourceDigest(readFileSync(join(root, 'src', path)))]);
  return {
    gitHead: git('rev-parse', 'HEAD'),
    gitBranch: git('branch', '--show-current') || null,
    npmLockSha256: sourceDigest(readFileSync(join(root, 'package-lock.json'))),
    designInputs: sorted(design),
    ...(designSdk === undefined ? {} : { designSdk }),
  };
}

export async function buildPlugin(uiSource = packageDir) {
  const root = realpathSync(uiSource);
  const source = join(root, 'src');
  const useSnapshot = root === packageDir;
  const receipt = useSnapshot ? JSON.parse(readFileSync(receiptPath, 'utf8')) : null;
  const revision = receipt?.revision ?? ottoRevision(root);
  if (Object.hasOwn(revision, 'designSdk')
    && (revision.designSdk !== designSdkVersion || !isDesignProvenance(revision.designInputs))) {
    throw new Error('Invalid design SDK in the source snapshot');
  }
  const require = createRequire(join(packageDir, 'package.json'));
  const loadTool = (name) => import(pathToFileURL(require.resolve(name)).href);
  const [{ build }, { svelte }] = await Promise.all([loadTool('vite'), loadTool('@sveltejs/vite-plugin-svelte')]);
  const entries = [...Object.values(routes), ...Object.values(embeds)];
  const entry = Object.fromEntries(entries.map(({ file, source: path }) => [basename(file, '.mjs'), join(source, path)]));
  const inputs = new Map();
  const hosts = new Map();
  const snapshot = (path, target, key) => {
    if (path !== realpathSync(path)) throw new Error(`Snapshot input is a symbolic link: ${key}`);
    const content = readFileSync(path);
    const digest = sourceDigest(content);
    const previous = target.get(key);
    if (previous && previous !== digest) throw new Error(`Source changed during build: ${key}`);
    target.set(key, digest);
    return content;
  };
  const existsInSnapshot = (path) => Object.keys(receipt.hostInputs).some((id) => id.split('?')[0] === hostId(relative(source, path)));
  const assetRel = (asset) => `otto-assets/${asset}`;
  const virtualAsset = '\0otto-packager-asset:';
  const assetPath = (asset) => receipt ? join(source, assetRel(asset)) : join(root, '..', asset);
  const readAsset = (asset) => snapshot(assetPath(asset), inputs, assetRel(asset));
  const isAsset = (rel) => contract.assets.some((asset) => assetRel(asset) === rel);
  const pathForInput = (rel) => isAsset(rel) ? assetPath(rel.slice('otto-assets/'.length)) : join(source, rel);
  const workerPath = (path) => contract.workerOwned.includes(path);
  const workerContract = {
    ...contract,
    owned: (path) => contract.owned(path) || workerPath(path),
    hostAllowed: () => false,
  };
  const imports = (worker = false) => ({
    name: worker ? 'otto-plugin-worker-imports' : 'otto-plugin-host-imports',
    enforce: 'pre',
    async resolveId(specifier, importer) {
      if (worker && importer && workerContract.owned(relative(source, importer.split('?')[0]))) {
        if (!specifier.startsWith('.') && !specifier.startsWith('/') && !specifier.startsWith('\0')) {
          const dep = await this.resolve(specifier, fileURLToPath(import.meta.url), { skipSelf: true });
          if (!dep) throw new Error(`Install the worker dependency ${specifier} in this plugin UI package`);
          return dep;
        }
        const physical = resolve(dirname(importer.split('?')[0]), specifier.split('?')[0]);
        const candidates = [physical, `${physical}.ts`, `${physical}.js`, `${physical}.mjs`];
        if (candidates.some((path) => workerPath(relative(source, path)))) return null;
      }
      const dep = classifyImport(specifier, importer, source, worker ? workerContract : contract, receipt ? existsInSnapshot : undefined);
      if (!dep) return null;
      if (dep.asset) {
        // Vite's JSON and ?raw plugins must not reparse the JavaScript this
        // virtual asset returns. Encode the path so its suffix is opaque.
        const id = Buffer.from(`${dep.asset}${dep.suffix ?? ''}`).toString('base64url');
        return `${virtualAsset}${id}`;
      }
      if (receipt && dep.path) hosts.set(dep.id, receipt.hostInputs[dep.id]);
      else if (dep.path) snapshot(dep.path, hosts, dep.id);
      else hosts.set(dep.id, null);
      return { id: dep.id, external: true };
    },
    load(id) {
      if (id.startsWith(virtualAsset)) {
        const [asset, type] = Buffer.from(id.slice(virtualAsset.length), 'base64url').toString('utf8').split('?');
        const value = readAsset(asset).toString('utf8');
        if (type === 'raw') return `export default ${JSON.stringify(value)};`;
        if (asset.endsWith('.json') && type === undefined) return `export default ${JSON.stringify(JSON.parse(value))};`;
        throw new Error(`Declared asset ${asset} must be JSON or imported with ?raw`);
      }
      if (id.startsWith('\0')) return null;
      const path = id.split('?')[0];
      const rel = relative(source, path);
      if (!(worker ? workerContract : contract).owned(rel)) return null;
      snapshot(path, inputs, rel);
      return null;
    },
  });

  const emitProvenance = process.env.OTTO_EMIT_UI_PROVENANCE === '1';
  const workerChunks = new Map();
  const collectWorkerChunks = () => ({
    name: 'otto-ui-worker-provenance',
    generateBundle(_options, output) {
      for (const chunk of Object.values(output)) {
        if (chunk.type === 'chunk') workerChunks.set(chunk.fileName, chunk);
      }
    },
  });
  const result = await build({
    root,
    configFile: false,
    tsconfig: join(packageDir, 'tsconfig.json'),
    publicDir: false,
    base: './',
    logLevel: 'warn',
    plugins: [imports(), svelte({ configFile: false, compilerOptions: { rootDir: root } })],
    worker: {
      format: 'es',
      plugins: () => [imports(true), ...(emitProvenance ? [collectWorkerChunks()] : [])],
      rolldownOptions: {
        cwd: root,
        output: { entryFileNames: 'workers/[name]-[hash].mjs', chunkFileNames: 'workers/[name]-[hash].mjs' },
      },
    },
    build: {
      write: false,
      // Library-mode dynamic imports do not load their own emitted CSS. Give
      // the host one stylesheet covering initial pages and delayed panels.
      cssCodeSplit: false,
      lib: { entry, formats: ['es'], cssFileName: `${plugin}-ui` },
      rolldownOptions: {
        cwd: root,
        output: { entryFileNames: '[name].mjs', chunkFileNames: 'chunks/[name]-[hash].mjs' },
      },
    },
  });

  const chunks = Array.isArray(result) ? result.flatMap(({ output }) => output) : result.output;
  const files = new Map(chunks.map((item) => [item.fileName, item.type === 'asset' ? item.source : item.code]));
  for (const entry of entries) {
    const chunk = chunks.find((chunk) => chunk.fileName === entry.file);
    if (chunk?.type !== 'chunk' || !chunk.exports.includes(entry.export)) {
      throw new Error(`Missing ${entry.export} export in ${entry.file}`);
    }
  }
  const sourceFiles = new Map([...inputs].map(([path]) => [path, snapshot(pathForInput(path), inputs, path)]));
  if (!receipt) {
    for (const [id, digest] of hosts) {
      if (digest) snapshot(join(source, id.slice('@otto/host/'.length).split('?')[0]), hosts, id);
    }
    if (json(ottoRevision(root)) !== json(revision)) throw new Error('Otto revision, design or npm lockfile changed during build');
  }

  const external = new Set(chunks.filter((item) => item.type === 'chunk')
    .flatMap((item) => [...item.imports, ...item.dynamicImports])
    .filter((id) => !files.has(id)));
  for (const id of external) {
    if (!hosts.has(id)) throw new Error(`Unrecorded external module: ${id}`);
  }

  // An isolated browser worker bundles shared libraries because it cannot
  // use the main document's module loader. Their primary owner is still Otto.
  const sharedWorkerInputs = contract.workerOwned.filter((path) => inputs.has(path) && !contract.owned(path));
  if (emitProvenance) {
    const emitted = [...chunks, ...workerChunks.values()];
    files.set(provenanceFile, json(bundleProvenance(plugin, source, inputs, emitted, files, sharedWorkerInputs)));
  }
  const manifest = {
    schema: 1,
    plugin,
    routes,
    embeds,
    styles: chunks.filter((item) => item.type === 'asset' && item.fileName.endsWith('.css')).map((item) => item.fileName).sort(),
    hostModules: [...external].sort(),
    source: {
      ...revision, inputs: sorted(inputs), hostInputs: sorted(hosts),
      ...(sharedWorkerInputs.length ? { sharedWorkerInputs } : {}),
    },
    assets: sorted([...files].map(([name, content]) => [name, sourceDigest(content)])),
  };
  files.set('manifest.json', json(manifest));
  return { manifest, files, sourceFiles };
}

async function refresh(source) {
  if (realpathSync(source) === packageDir) throw new Error('Refresh requires an Otto UI checkout');
  const { manifest, sourceFiles } = await buildPlugin(source);
  const { inputs, hostInputs, sharedWorkerInputs, ...revision } = manifest.source;
  const previous = existsSync(receiptPath) ? JSON.parse(readFileSync(receiptPath, 'utf8')).inputs : {};
  for (const [file] of sourceFiles) {
    const target = join(sourceDir, file);
    const stat = lstatSync(target, { throwIfNoEntry: false });
    if (!stat) continue;
    if (!stat.isFile() || realpathSync(target) !== target) throw new Error(`Refresh target is not a real file: ${file}`);
    const actual = sourceDigest(readFileSync(target));
    if (actual !== previous[file] && actual !== inputs[file]) {
      throw new Error(`Refresh would overwrite a local plugin edit: ${file}`);
    }
  }
  for (const [file, content] of sourceFiles) {
    const target = join(sourceDir, file);
    mkdirSync(dirname(target), { recursive: true });
    if (realpathSync(dirname(target)) !== dirname(target)) throw new Error(`Refusing to write outside the snapshot: ${file}`);
    writeFileSync(target, content);
  }
  writeFileSync(receiptPath, json({ revision, inputs, hostInputs }));
  console.log(`Refreshed ${sourceFiles.size} plugin files from Otto ${revision.gitHead}`);
}

async function writeArtifact() {
  const { files } = await buildPlugin();
  const digest = sourceDigest(files.get('manifest.json'));
  const dist = join(packageDir, 'dist');
  mkdirSync(dist, { recursive: true });
  if (realpathSync(dist) !== dist) throw new Error('The output directory must not be a symbolic link');
  const out = join(dist, digest);
  const manifestPath = join(out, 'manifest.json');
  if (existsSync(manifestPath)) {
    for (const [name, content] of files) {
      if (sourceDigest(readFileSync(join(out, name))) !== sourceDigest(content)) throw new Error(`Existing artifact does not match its identity: ${name}`);
    }
  } else {
    const stage = mkdtempSync(join(dist, '.partial-'));
    try {
      for (const [name, contents] of files) {
        const path = join(stage, name);
        mkdirSync(dirname(path), { recursive: true });
        writeFileSync(path, contents);
      }
      renameSync(stage, out);
    } catch (error) {
      if (!existsSync(manifestPath)) throw error;
    } finally {
      rmSync(stage, { recursive: true, force: true });
    }
  }
  console.log(relative(packageDir, manifestPath));
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [command, source, ...extra] = process.argv.slice(2);
  if (!command) await writeArtifact();
  else if (command === 'refresh' && source && !extra.length) await refresh(source);
  else throw new Error('Usage: node build.mjs [refresh <path-to-Otto-ui>]');
}
