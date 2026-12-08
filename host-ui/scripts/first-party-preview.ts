import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { searchForWorkspaceRoot, type Plugin } from 'vite';

const ID = 'virtual:otto-first-party-preview';
const HOST_PREFIX = '@otto/host/';
const UI_ROOT = fileURLToPath(new URL('..', import.meta.url));
const HOST_LIBRARIES = {
  lib: resolve(UI_ROOT, 'src/lib'),
  modules: resolve(UI_ROOT, 'src/modules'),
  shell: resolve(UI_ROOT, 'src/shell'),
  styles: resolve(UI_ROOT, 'src'),
};
const HOST_ENTRY = resolve(UI_ROOT, 'src/main.ts');
const PLUGIN_ROUTES = {
  agents: ['agents', 's'],
  api: ['api'],
  aws: ['aws'],
  browser: ['browser'],
  ci: ['ci'],
  connectors: ['connections', 'database', 'brokers'],
  containers: ['containers'],
  git: ['git'],
  home: ['home'],
  ide: ['ide', 'workbench'],
  insights: ['insights'],
  kubernetes: ['kubernetes'],
  mcp: ['mcp'],
  'personal-agents': ['personal-agents', 'scheduled-tasks'],
  product: ['product', 'design', 'canvas'],
  rooms: ['rooms', 'room', 'room-host'],
  'skills-lab': ['skills-eval'],
  threads: ['threads'],
  usage: ['usage'],
  vault: ['vault'],
  workflows: ['workflows', 'loops'],
};

const packageMetadata = JSON.parse(readFileSync(resolve(UI_ROOT, 'package.json'), 'utf8')) as {
  dependencies: Record<string, string>;
  devDependencies: Record<string, string>;
};
const HOST_PACKAGES = new Set([
  ...Object.keys(packageMetadata.dependencies),
  ...Object.keys(packageMetadata.devDependencies),
  // The host renderers import this shared sanitizer pinned by npm overrides.
  'dompurify',
]);

function isInside(root: string, file: string): boolean {
  const path = relative(root, file);
  return Boolean(path) && path !== '..' && !path.startsWith('..' + sep) && !isAbsolute(path);
}

interface Manifest {
  schema: number;
  plugin: string;
  routes: Record<string, { file: string; export: string; source: string }>;
  embeds: Record<string, { file: string; source: string }>;
  styles: string[];
  hostModules: string[];
  source: {
    inputs: Record<string, string>;
    hostInputs: Record<string, string>;
    sharedWorkerInputs?: string[];
  };
  assets: Record<string, string>;
}

function fileDigest(file: string): string {
  return createHash('sha256').update(readFileSync(file)).digest('hex');
}

function loadArtifact(path: string, slug: string, expectedRoutes: string[]) {
  const root = dirname(realpathSync(path));
  const manifest = JSON.parse(readFileSync(path, 'utf8')) as Manifest;
  if (manifest.schema !== 1 || manifest.plugin !== slug) {
    throw new Error(`Unsupported ${slug} plugin UI manifest`);
  }
  const actualRoutes = Object.keys(manifest.routes);
  if (actualRoutes.length !== expectedRoutes.length || expectedRoutes.some((key) => !actualRoutes.includes(key))) {
    throw new Error(`${slug} UI must supply routes ${expectedRoutes.join(', ')}`);
  }
  const files = new Map<string, string>();
  for (const [name, digest] of Object.entries(manifest.assets)) {
    const file = realpathSync(resolve(root, name));
    if (!isInside(root, file) || fileDigest(file) !== digest) {
      throw new Error(`Invalid ${slug} plugin UI asset ${name}`);
    }
    files.set(name, file);
  }
  const asset = (name: string, suffix: string) => {
    const file = files.get(name);
    if (!file?.endsWith(suffix)) throw new Error(`Missing ${slug} plugin UI asset ${name}`);
    return file;
  };
  const modules = new Map<string, string>();
  // Rolldown's chunk metadata can omit imports its transforms synthesized.
  // The packager also records each external that its resolver validated.
  for (const id of new Set([...manifest.hostModules, ...Object.keys(manifest.source.hostInputs)])) {
    const parts = id.split('/');
    const pkg = parts.slice(0, id.startsWith('@') ? 2 : 1).join('/');
    if (!id.startsWith(HOST_PREFIX) && HOST_PACKAGES.has(pkg) && !parts.some((part) => part === '.' || part === '..')) {
      modules.set(id, id);
      continue;
    }
    if (!id.startsWith(HOST_PREFIX)) throw new Error(`Unknown ${slug} plugin UI import ${id}`);
    const [spec, query, extra] = id.slice(HOST_PREFIX.length).split('?');
    if (extra !== undefined || (query !== undefined && query !== 'url')) {
      throw new Error(`Unknown ${slug} plugin UI import ${id}`);
    }
    const namespace = spec.split('/')[0];
    const library = Object.entries(HOST_LIBRARIES).find(([name]) => name === namespace)?.[1];
    if (!library) throw new Error(`Unknown ${slug} plugin UI import ${id}`);
    const file = realpathSync(resolve(library, spec.slice(namespace.length + 1)));
    if (!isInside(library, file)) throw new Error(`Preview import leaves Otto's UI sources: ${id}`);
    if (fileDigest(file) !== manifest.source.hostInputs[id]) {
      throw new Error(`${slug} plugin UI was built for a different host module: ${id}`);
    }
    modules.set(id, query ? `${file}?${query}` : file);
  }
  const helper = `loadStyles_${slug.replaceAll('-', '_')}`;
  const routes = expectedRoutes.map((key) => {
    const entry = manifest.routes[key];
    if (entry.export !== 'default') throw new Error(`Invalid ${slug} plugin UI route ${key}`);
    return `${JSON.stringify(key)}: () => Promise.all([${helper}(), import(${JSON.stringify(asset(entry.file, '.mjs'))})]).then(([, page]) => page)`;
  });
  const styles = manifest.styles.map((name) => `import(${JSON.stringify(asset(name, '.css'))})`);
  const sharedWorkerInputs = new Set(manifest.source.sharedWorkerInputs ?? []);
  for (const path of sharedWorkerInputs) {
    const file = resolve(UI_ROOT, 'src', path);
    if (!path.startsWith('lib/') || !isInside(HOST_LIBRARIES.lib, file)
      || fileDigest(file) !== manifest.source.inputs[path]) {
      throw new Error(`Invalid ${slug} shared browser-worker input ${path}`);
    }
  }
  const ownedSources = new Set(Object.keys(manifest.source.inputs)
    .filter((path) => !sharedWorkerInputs.has(path))
    .map((path) => resolve(UI_ROOT, 'src', path)));
  const sourceAliases = new Map<string, string>();
  for (const entry of [...Object.values(manifest.routes), ...Object.values(manifest.embeds)]) {
    const source = resolve(UI_ROOT, 'src', entry.source);
    const file = asset(entry.file, '.mjs');
    if (!ownedSources.has(source)) throw new Error(`${slug} entry does not own ${entry.source}`);
    const previous = sourceAliases.get(source);
    if (previous && previous !== file) {
      // Several exports can describe the same source. Use the first entry,
      // which is the route or the embed containing its complete exports.
      continue;
    }
    sourceAliases.set(source, file);
  }
  return {
    slug,
    root,
    modules,
    routes,
    ownedSources,
    sourceAliases,
    loader: `const ${helper} = (() => {
      let styles;
      return () => styles ??= Promise.all([${styles.join(',')}]).catch((error) => {
        styles = undefined;
        throw error;
      });
    })();`,
  };
}

/** Serve a checked, locally built artifact against the live host's singletons. */
export function firstPartyPreview(): Plugin {
  let artifacts: ReturnType<typeof loadArtifact>[] = [];
  let sourceAliases = new Map<string, string>();
  let prebuilt = false;
  return {
    name: 'otto-first-party-preview',
    enforce: 'pre',
    config(_config, { command }) {
      prebuilt = command === 'build' && process.env.OTTO_BUILD_PLUGIN_UI === '1';
      if (command !== 'serve' && !prebuilt) return;
      artifacts = Object.entries(PLUGIN_ROUTES).flatMap(([slug, routes]) => {
        const env = `OTTO_DEV_${slug.replaceAll('-', '_').toUpperCase()}_UI_MANIFEST`;
        const path = process.env[env] ??
          (slug === 'connectors' ? process.env.OTTO_DEV_CONNECTOR_UI_MANIFEST : undefined);
        return path ? [loadArtifact(path, slug, routes)] : [];
      });
      sourceAliases = new Map(artifacts.flatMap((artifact) => Array.from(artifact.sourceAliases)));
      if (prebuilt && !artifacts.length) throw new Error('OTTO_BUILD_PLUGIN_UI requires at least one plugin UI manifest');
      if (!artifacts.length) return;
      return { server: { fs: { allow: [searchForWorkspaceRoot(UI_ROOT), ...artifacts.map(({ root }) => root)] } } };
    },
    resolveId(id, importer) {
      if (id === ID) return '\0' + ID;
      if (!artifacts.length || !importer) return;
      const original = importer.split('?')[0];
      const artifact = artifacts.find(({ root }) => isInside(root, original));
      const target = artifact?.modules.get(id);
      if (target) return this.resolve(sourceAliases.get(target) ?? target, HOST_ENTRY, { skipSelf: true });
      if ((id.startsWith('.') || isAbsolute(id)) && isInside(UI_ROOT, original)) {
        const file = resolve(dirname(original), id);
        return sourceAliases.get(file) ?? sourceAliases.get(file + '.ts') ?? sourceAliases.get(file + '.svelte');
      }
    },
    load(id) {
      if (id !== '\0' + ID) return;
      return `${artifacts.map(({ loader }) => loader).join('\n')}
        export default {${artifacts.flatMap(({ routes }) => routes).join(',')}};`;
    },
    buildEnd(error) {
      if (!prebuilt || error) return;
      const owned = new Set(artifacts.flatMap(({ ownedSources }) => [...ownedSources]));
      const remaining = Array.from(this.getModuleIds()).filter((id) => owned.has(id.split('?')[0]));
      if (remaining.length) {
        const edges = remaining.flatMap((id) => {
          const info = this.getModuleInfo(id);
          return [...(info?.importers ?? []), ...(info?.dynamicImporters ?? [])]
            .filter((parent) => !owned.has(parent.split('?')[0]))
            .map((parent) => `${relative(UI_ROOT, parent)} -> ${relative(UI_ROOT, id)}`);
        });
        this.error(`${remaining.length} plugin UI modules still enter the Otto build:\n${[...new Set(edges)].sort().join('\n')}`);
      }
    },
  };
}
