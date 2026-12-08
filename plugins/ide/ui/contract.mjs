import { statSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';

export const buildContract = {
  routes: {
    ide: { file: 'ide.mjs', export: 'default', source: 'modules/ide/IdePage.svelte' },
    workbench: { file: 'workbench.mjs', export: 'default', source: 'modules/ide/ScratchesRedirect.svelte' },
  },
  embeds: {
    windowTitle: {
      file: 'ide-window-title.mjs',
      export: 'ideWindowTitle',
      source: 'modules/ide/store/ideWindowTitle.svelte.ts',
    },
  },
};

const otherAppModules = new Set([
  'modules/canvas/d2.ts',
  'modules/vault/vault.svelte.ts',
]);

export function isIdeSource(relativePath) {
  return relativePath.startsWith('modules/ide/');
}

export function classifyImport(specifier, importer, source, exists = (path) => statSync(path, { throwIfNoEntry: false })?.isFile()) {
  if (!importer || !isIdeSource(relative(source, importer.split('?')[0]))) return null;
  if (specifier.startsWith('\0')) return null;
  if (!specifier.startsWith('.') && !isAbsolute(specifier)) return { id: specifier };

  const target = resolve(dirname(importer), specifier);
  const rel = relative(source, target);
  if (isIdeSource(rel)) return null;
  const candidates = [target, `${target}.ts`, `${target}.svelte`, `${target}.js`, `${target}/index.ts`];
  if (!rel.startsWith('lib/') && !candidates.some((path) => otherAppModules.has(relative(source, path)))) {
    throw new Error(`Import outside IDE and its host interface: ${rel}`);
  }
  const path = candidates.find(exists);
  if (!path) throw new Error(`IDE import references a missing host module: ${rel}`);
  const hostPath = relative(source, path);
  if (!hostPath.startsWith('lib/') && !otherAppModules.has(hostPath)) {
    throw new Error(`Import outside IDE and its host interface: ${hostPath}`);
  }
  return { id: `@otto/host/${hostPath}`, path };
}
