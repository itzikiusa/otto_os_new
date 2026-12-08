import { makeGitStylePlan } from './style-plan.mjs';
import { bundleProvenance, provenanceFile } from './bundle-provenance.mjs';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { basename, dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { buildContract, classifyImport, isGitSource } from './contract.mjs';

const packageDir = dirname(fileURLToPath(import.meta.url));
const sourceDir = join(packageDir, 'src');
const receiptPath = join(packageDir, 'source-snapshot.json');
const sourceDigest = (content) => createHash('sha256').update(content).digest('hex');
const sorted = (entries) => Object.fromEntries([...entries].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
const json = (value) => `${JSON.stringify(value, null, 2)}\n`;
const hostId = (relativePath) => `@otto/host/${relativePath}`;

function ottoRevision(root) {
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim();
  const design = ['app.css', 'lib/tokens.css'].map((path) => [path, sourceDigest(readFileSync(join(root, 'src', path)))]);
  return {
    gitHead: git('rev-parse', 'HEAD'),
    gitBranch: git('branch', '--show-current') || null,
    npmLockSha256: sourceDigest(readFileSync(join(root, 'package-lock.json'))),
    designInputs: sorted(design),
  };
}

export async function buildGit(uiSource = packageDir) {
  const root = realpathSync(uiSource);
  const source = join(root, 'src');
  const useSnapshot = root === packageDir;
  const receipt = useSnapshot ? JSON.parse(readFileSync(receiptPath, 'utf8')) : null;
  const revision = receipt?.revision ?? ottoRevision(root);
  const require = createRequire(join(packageDir, 'package.json'));
  const loadTool = (name) => import(pathToFileURL(require.resolve(name)).href);
  const [{ build }, { svelte }] = await Promise.all([loadTool('vite'), loadTool('@sveltejs/vite-plugin-svelte')]);
  const entries = [...Object.values(buildContract.routes), ...Object.values(buildContract.embeds)];
  const entry = Object.fromEntries(entries.map(({ file, source: path }) => [basename(file, '.mjs'), join(source, path)]));
  const inputs = new Map();
  const hosts = new Map();
  const snapshot = (path, target, key) => {
    const content = readFileSync(path);
    const digest = sourceDigest(content);
    const previous = target.get(key);
    if (previous && previous !== digest) throw new Error(`Source changed during build: ${key}`);
    target.set(key, digest);
    return content;
  };
  const existsInSnapshot = (path) => Object.hasOwn(receipt.hostInputs, hostId(relative(source, path)));

  const emitProvenance = process.env.OTTO_EMIT_UI_PROVENANCE === '1';
  const outputs = async (cssCodeSplit) => {
    const result = await build({
      root,
      configFile: false,
      tsconfig: join(packageDir, 'tsconfig.json'),
      publicDir: false,
      base: './',
      logLevel: 'warn',
      plugins: [
        {
          name: 'otto-git-host-imports',
          enforce: 'pre',
          resolveId(specifier, importer) {
            const dep = classifyImport(specifier, importer, source, receipt ? existsInSnapshot : undefined);
            if (!dep) return null;
            if (receipt && dep.path) hosts.set(dep.id, receipt.hostInputs[dep.id]);
            else if (dep.path) snapshot(dep.path, hosts, dep.id);
            else hosts.set(dep.id, null);
            return { id: dep.id, external: true };
          },
          load(id) {
            const rel = relative(source, id);
            if (!isGitSource(rel) || id.includes('?')) return null;
            if (id !== realpathSync(id)) throw new Error(`Git sources must be real files within the source tree: ${rel}`);
            return snapshot(id, inputs, rel).toString('utf8');
          },
        },
        svelte({ configFile: false, compilerOptions: { rootDir: root } }),
      ],
      build: {
        write: false,
        // Library-mode dynamic imports do not load their own emitted CSS. Give
        // the host one stylesheet covering initial pages and delayed panels.
        cssCodeSplit,
        lib: { entry, formats: ['es'], cssFileName: 'git-ui' },
        rolldownOptions: {
          cwd: root,
          output: { entryFileNames: '[name].mjs', chunkFileNames: 'chunks/[name]-[hash].mjs' },
        },
      },
    });
    return Array.isArray(result) ? result.flatMap(({ output }) => output) : result.output;
  };
  const chunks = await outputs(false);
  const split = process.env.OTTO_EMIT_GIT_STYLE_PLAN === '1' ? await outputs(true) : null;
  const files = new Map(chunks.map((item) => [item.fileName, item.type === 'asset' ? item.source : item.code]));
  for (const entry of entries) {
    const chunk = chunks.find((chunk) => chunk.fileName === entry.file);
    if (chunk?.type !== 'chunk' || !chunk.exports.includes(entry.export)) {
      throw new Error(`Missing ${entry.export} export in ${entry.file}`);
    }
  }
  const sourceFiles = new Map([...inputs].map(([path]) => [path, snapshot(join(source, path), inputs, path)]));
  if (!receipt) {
    for (const [id, digest] of hosts) {
      if (digest) snapshot(join(source, id.slice('@otto/host/'.length)), hosts, id);
    }
    if (json(ottoRevision(root)) !== json(revision)) throw new Error('Otto revision, design or npm lockfile changed during build');
  }

  const external = new Set(chunks.filter((item) => item.type === 'chunk')
    .flatMap((item) => [...item.imports, ...item.dynamicImports])
    .filter((id) => !files.has(id)));
  for (const id of external) {
    if (!hosts.has(id)) throw new Error(`Unrecorded external module: ${id}`);
  }

  const styles = chunks.filter((item) => item.type === 'asset' && item.fileName.endsWith('.css')).map((item) => item.fileName).sort();
  let stylePlan;
  if (split) {
    if (styles.length !== 1) throw new Error('Git CSS plan expects one original aggregate stylesheet');
    const { parse } = createRequire(require.resolve('vite'))('postcss');
    const planned = makeGitStylePlan(chunks, split, files.get(styles[0]), parse);
    stylePlan = planned.stylePlan;
    for (const [name, css] of planned.sheets) files.set(name, css);
  }
  if (emitProvenance) files.set(provenanceFile, json(bundleProvenance("git", source, inputs, chunks, files)));
  const manifest = {
    schema: 1,
    plugin: 'git',
    ...buildContract,
    styles,
    ...(stylePlan ? { stylePlan } : {}),
    hostModules: [...external].sort(),
    source: { ...revision, inputs: sorted(inputs), hostInputs: sorted([...hosts].filter(([id]) => external.has(id))) },
    assets: sorted([...files].map(([name, content]) => [name, sourceDigest(content)])),
  };
  files.set('manifest.json', json(manifest));
  return { manifest, files, sourceFiles };
}

async function refresh(source) {
  if (realpathSync(source) === packageDir) throw new Error('Refresh requires an Otto UI checkout');
  const { manifest, sourceFiles } = await buildGit(source);
  const { inputs, hostInputs, ...revision } = manifest.source;
  const previous = existsSync(receiptPath) ? JSON.parse(readFileSync(receiptPath, 'utf8')).inputs : {};
  for (const [file] of sourceFiles) {
    const target = join(sourceDir, file);
    if (!existsSync(target)) continue;
    const actual = sourceDigest(readFileSync(target));
    if (realpathSync(target) !== target || (actual !== previous[file] && actual !== inputs[file])) {
      throw new Error(`Refresh would overwrite a local Git edit: ${file}`);
    }
  }
  for (const [file, content] of sourceFiles) {
    const target = join(sourceDir, file);
    mkdirSync(dirname(target), { recursive: true });
    if (realpathSync(dirname(target)) !== dirname(target)) throw new Error(`Refusing to write outside the snapshot: ${file}`);
    writeFileSync(target, content);
  }
  writeFileSync(receiptPath, json({ revision, inputs, hostInputs }));
  console.log(`Refreshed ${sourceFiles.size} Git files from Otto ${revision.gitHead}`);
}

async function writeArtifact() {
  const { files } = await buildGit();
  const digest = sourceDigest(files.get('manifest.json'));
  const dist = join(packageDir, 'dist');
  mkdirSync(dist, { recursive: true });
  const out = join(dist, digest);
  const manifestPath = join(out, 'manifest.json');
  if (!existsSync(manifestPath)) {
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
  for (const [name, contents] of files) {
    const existing = readFileSync(join(out, name));
    if (sourceDigest(existing) !== sourceDigest(contents)) throw new Error(`Artifact checksum mismatch: ${name}`);
  }
  console.log(relative(packageDir, manifestPath));
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [command, source, ...extra] = process.argv.slice(2);
  if (!command) await writeArtifact();
  else if (command === 'refresh' && source && !extra.length) await refresh(source);
  else throw new Error('Usage: node build.mjs [refresh <path-to-Otto-ui>]');
}
