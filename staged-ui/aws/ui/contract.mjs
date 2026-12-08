import { statSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve } from 'node:path';

const slug = /^[a-z][a-z0-9-]*$/;
const identifier = /^[A-Za-z_$][A-Za-z0-9_$]*$/;
const record = (value) => value && typeof value === 'object' && !Array.isArray(value);
const cleanPath = (path) => typeof path === 'string' && /^(?:[A-Za-z0-9_.-]+\/)*[A-Za-z0-9_.-]+\/?$/.test(path) && !path.split('/').some((part) => part === '.' || part === '..');
const covers = (rule, path) => rule.endsWith('/') ? path.startsWith(rule) : rule === path;
const paths = (list) => Array.isArray(list) && list.every(cleanPath);

export function readContract(config) {
  if (!record(config) || !slug.test(config.plugin ?? '') || !paths(config.owned) || !config.owned.length || !record(config.routes) || !Object.keys(config.routes).length) {
    throw new Error('plugin.json requires a plugin slug, owned paths and canonical routes');
  }
  const host = config.host ?? [];
  const assets = config.assets ?? [];
  const externalOwned = config.externalOwned ?? [];
  const workerOwned = config.workerOwned ?? [];
  if (!paths(host) || !paths(assets) || !paths(externalOwned) || !paths(workerOwned) || [...assets, ...workerOwned].some((path) => path.endsWith('/')) || !record(config.embeds ?? {})) {
    throw new Error('plugin.json uses path lists for host/assets/externalOwned/workerOwned and an object for embeds');
  }
  const excluded = (path) => externalOwned.some((rule) => covers(rule, path));
  const owned = (path) => !excluded(path) && config.owned.some((rule) => covers(rule, path));
  const hostAllowed = (path) => path.startsWith('lib/') || [...host, ...externalOwned].some((rule) => covers(rule, path));
  const files = new Set();
  function entry(id, source, file, name) {
    if (!/^[a-zA-Z][a-zA-Z0-9-]*$/.test(id) || !cleanPath(source) || !owned(source) || typeof file !== 'string' || !/^[a-z][a-z0-9-]*\.mjs$/.test(file) || typeof name !== 'string' || !identifier.test(name) || files.has(file)) {
      throw new Error(`Invalid or duplicate UI entry: ${id}`);
    }
    files.add(file);
    return { file, export: name, source };
  }
  const routes = Object.fromEntries(Object.entries(config.routes).map(([id, source]) => [id, entry(id, source, `${id}.mjs`, 'default')]));
  const embeds = Object.fromEntries(Object.entries(config.embeds ?? {}).map(([id, spec]) => {
    if (!record(spec)) throw new Error(`Invalid UI embed: ${id}`);
    return [id, entry(id, spec.source, spec.file, spec.export)];
  }));
  return { plugin: config.plugin, routes, embeds, owned, excluded, hostAllowed, assets, workerOwned };
}

const fileExists = (path) => statSync(path, { throwIfNoEntry: false })?.isFile();

export function classifyImport(specifier, importer, source, contract, exists = fileExists) {
  if (!importer || !contract.owned(relative(source, importer.split('?')[0])) || specifier.startsWith('\0')) return null;
  if (!specifier.startsWith('.') && !isAbsolute(specifier)) return { id: specifier };

  const [pathPart, suffix] = specifier.split(/(?=\?)/, 2);
  const target = resolve(dirname(importer.split('?')[0]), pathPart);
  const rel = relative(source, target);
  const asset = relative(resolve(source, '../..'), target);
  if (contract.assets.includes(asset)) return { asset, suffix };
  const candidates = [target, `${target}.ts`, `${target}.svelte`, `${target}.js`, `${target}.mjs`, `${target}/index.ts`, `${target}/index.js`];
  if (contract.owned(rel) && !candidates.some((candidate) => contract.excluded(relative(source, candidate)))) return null;
  const allowed = candidates.filter((candidate) => contract.hostAllowed(relative(source, candidate)));
  if (allowed.length === 0) throw new Error(`Import outside ${contract.plugin} and its host interface: ${rel} (from ${relative(source, importer)})`);
  const path = allowed.find(exists);
  if (!path) throw new Error(`Missing host module: ${rel} (from ${relative(source, importer)})`);
  return { id: `@otto/host/${relative(source, path)}${suffix ?? ''}`, path };
}
