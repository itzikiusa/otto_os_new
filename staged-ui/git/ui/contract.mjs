import { statSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';

const component = (file, name) => ({ file, export: 'default', source: `modules/git/${name}.svelte` });

export const buildContract = {
  routes: {
    git: component('git.mjs', 'GitPage'),
  },
  embeds: {
    gitPanel: component('git-panel.mjs', 'GitPanel'),
    gitAccounts: component('git-accounts.mjs', 'GitAccounts'),
    createPr: component('create-pr.mjs', 'CreatePr'),
    commitCard: component('commit-card.mjs', 'CommitCard'),
    gitPush: { file: 'git-push.mjs', export: 'runPush', source: 'modules/git/pushFlow.ts' },
  },
};

export function isGitSource(path) {
  return path.startsWith('modules/git/');
}

const sharedFeatures = new Set([
  'modules/agents/JiraIssuePicker.svelte',
  'modules/settings/sections.ts',
]);

/** Git owns its view and workflows. Resolve shared modules to the live host. */
export function classifyImport(specifier, importer, source, exists = (path) => statSync(path, { throwIfNoEntry: false })?.isFile()) {
  if (!importer || !isGitSource(relative(source, importer.split('?')[0]))) return null;
  if (specifier.startsWith('\0')) return null;
  if (!specifier.startsWith('.') && !isAbsolute(specifier)) return { id: specifier };

  const target = resolve(dirname(importer), specifier);
  const rel = relative(source, target);
  if (isGitSource(rel)) return null;
  const candidates = [target, `${target}.ts`, `${target}.svelte`, `${target}.js`, resolve(target, 'index.ts')];
  const hostPaths = candidates.filter((path) => {
    const key = relative(source, path);
    return key.startsWith('lib/') || sharedFeatures.has(key);
  });
  if (!hostPaths.length) throw new Error(`Import outside Git and its host interface: ${rel}`);
  const path = hostPaths.find(exists);
  if (!path) throw new Error(`Git import references a missing host module: ${rel}`);
  return { id: `@otto/host/${relative(source, path)}`, path };
}
