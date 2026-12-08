import type { Component } from 'svelte';
import { checkedStylePlan, stylesForEntry } from './installedPluginStyles.ts';
import type { FirstPartyUiActive, FirstPartyUiEntry, FirstPartyUiManifest, InstalledUiAbi, InstalledUiHostAbi } from './api/types/first-party-plugins';
import { hasInstalledPluginRoutes, installedPluginForRoute, INSTALLED_PLUGIN_UI_ROUTES, isConnectorsUiEmbed, matchesConnectorsUiEmbed, type InstalledPluginUiSlug } from './installedPluginUiRoutes.ts';

export class InstalledPluginUiRequiredError extends Error {
  constructor(slug: string) {
    super(`Install or update the ${slug} plugin to use this page.`);
  }
}

const PREFIX = '/first-party-plugins';
const ABI_URL = '/assets/otto-installed-plugin-abi.json';
const LOAD_TIMEOUT_MS = 4000;
const RELEASE_VERSION = /^v[0-9]+\.[0-9]+\.[0-9]+(?:-rc\.[0-9]+)?(?:\+source\.[a-f0-9]{12})?$/;
const ASSET = /^[A-Za-z0-9_-][A-Za-z0-9._-]*(?:\/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$/;
const HOST_STYLE = /^\/assets\/[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.css$/;

function manifestPath(active: FirstPartyUiActive, slug: InstalledPluginUiSlug): string | null {
  if (active.plugin !== slug || !RELEASE_VERSION.test(active.version)) return null;
  const path = `${PREFIX}/${slug}/${active.version}/ui/manifest.json`;
  return active.manifest === path ? path : null;
}

interface AssetPlan {
  module: string;
  styles: string[];
  packageStyles?: { level: number; files: string[] };
}

function assetPlan(active: FirstPartyUiActive, manifest: FirstPartyUiManifest, abi: InstalledUiAbi, slug: InstalledPluginUiSlug, entry: FirstPartyUiEntry | undefined, exportName: string): AssetPlan | null {
  const path = manifestPath(active, slug);
  if (!path || manifest.schema !== 1 || manifest.plugin !== slug || abi.schema !== 1) return null;
  if (manifest.source.npmLockSha256 !== abi.npmLockSha256) return null;
  if (Object.keys(abi.designInputs).length !== Object.keys(manifest.source.designInputs).length ||
    Object.entries(abi.designInputs).some(([file, hash]) => manifest.source.designInputs[file] !== hash)) return null;
  if (manifest.hostModules.some((id) => !Object.hasOwn(abi.hostInputs, id) || abi.hostInputs[id] !== manifest.source.hostInputs[id])) return null;

  if (!hasInstalledPluginRoutes(slug, manifest.routes)) return null;
  const declared = (file: string, ext: string) => ASSET.test(file) && file.endsWith(ext) && Object.hasOwn(manifest.assets, file);
  if (Object.entries(abi.requiredEmbeds ?? {}).some(([key, expected]) => {
    const required = Object.hasOwn(manifest.embeds, key) && manifest.embeds[key];
    return !required || required.source !== expected.source || required.export !== expected.export || !declared(required.file, '.mjs');
  })) return null;
  if (!entry || entry.export !== exportName || !declared(entry.file, '.mjs') || manifest.styles.some((file) => !declared(file, '.css'))) return null;
  if (abi.styles.some((file) => !HOST_STYLE.test(file))) return null;
  const base = path.slice(0, -'manifest.json'.length);
  const stylePlan = checkedStylePlan(manifest);
  if (stylePlan) {
    const { level, files } = stylesForEntry(manifest, entry.file, stylePlan);
    return { module: `${base}${entry.file}`, styles: abi.styles, packageStyles: { level, files: files.map((file) => `${base}${file}`) } };
  }
  return { module: `${base}${entry.file}`, styles: [...abi.styles, ...manifest.styles.map((file) => `${base}${file}`)] };
}

export function installedUiPlan(active: FirstPartyUiActive, manifest: FirstPartyUiManifest, abi: InstalledUiAbi, route: string) {
  const slug = installedPluginForRoute(route);
  return slug ? assetPlan(active, manifest, abi, slug, manifest.routes[route], 'default') : null;
}

export function installedUiEmbedPlan(active: FirstPartyUiActive, manifest: FirstPartyUiManifest, abi: InstalledUiAbi, slug: InstalledPluginUiSlug, key: string, exportName: string) {
  const entry = Object.hasOwn(manifest.embeds, key) ? manifest.embeds[key] : undefined;
  if (slug === 'connectors' && isConnectorsUiEmbed(key) && !matchesConnectorsUiEmbed(key, entry)) return null;
  return assetPlan(active, manifest, abi, slug, entry, exportName);
}

async function readJson<T>(path: string, signal: AbortSignal): Promise<T> {
  const reply = await globalThis.fetch(path, { credentials: 'same-origin', signal });
  if (!reply.ok) throw new Error(`Installed plugin UI answered ${reply.status}`);
  return await reply.json() as T;
}

interface PackageSelection {
  active: FirstPartyUiActive;
  abi: InstalledUiAbi;
  manifest: FirstPartyUiManifest;
  styles?: Promise<EnableStylesheet[]>;
  coverage?: { level: number; active: EnableStylesheet[]; anchor: Comment };
}

// Keep related routes on one active version for this document. A new
// document discovers the current version using the same compiled host ABI.
const selected = new Map<InstalledPluginUiSlug, Promise<PackageSelection>>();
let hostAbi: Promise<InstalledUiHostAbi> | undefined;

let scopes: Record<string, unknown> | undefined;

function configuredScope(slug: InstalledPluginUiSlug): boolean {
  if (typeof document === 'undefined') return false;
  if (!scopes) {
    const map = document.getElementById('otto-installed-plugin-map')?.textContent;
    if (!map) return false;
    try {
      scopes = (JSON.parse(map) as { scopes?: Record<string, unknown> }).scopes ?? {};
    } catch {
      return false;
    }
  }
  return Object.hasOwn(scopes, `${PREFIX}/${slug}/`);
}

function selectPackage(slug: InstalledPluginUiSlug, deadline: AbortSignal): Promise<PackageSelection> {
  const existing = selected.get(slug);
  if (existing) return existing;
  const selection = (async () => {
    const host = hostAbi ??= readJson<InstalledUiHostAbi>(ABI_URL, deadline).catch((error) => {
      hostAbi = undefined;
      throw error;
    });
    // New hosts include the verified versioned manifest. Older hosts still
    // serve it at the same public asset path. The host ABI can load in parallel.
    const discovery = readJson<FirstPartyUiActive>(`${PREFIX}/${slug}/active.json?include_manifest=1`, deadline).then(async (active) => {
      const path = manifestPath(active, slug);
      if (!path) throw new Error('Invalid installed plugin selection');
      const manifest = active.ui_manifest === undefined
        ? await readJson<FirstPartyUiManifest>(path, deadline)
        : active.ui_manifest;
      return { active, manifest };
    });
    const [hostReceipt, { active, manifest }] = await Promise.all([host, discovery]);
    const abi = (hostReceipt.schema === 1 || hostReceipt.schema === 2) && Object.hasOwn(hostReceipt.plugins, slug) && hostReceipt.plugins[slug];
    if (!abi) throw new Error('Missing host ABI for installed plugin');
    const route = INSTALLED_PLUGIN_UI_ROUTES[slug][0];
    if (!installedUiPlan(active, manifest, abi, route)) throw new Error('Incompatible installed plugin UI');
    return { active, abi, manifest };
  })().catch((error) => {
    selected.delete(slug);
    throw error;
  });
  selected.set(slug, selection);
  return selection;
}

/** Validate the selected package's required entry points without loading their code or styles. */
export async function verifyInstalledPluginEmbeds(
  slug: InstalledPluginUiSlug,
  exports: Readonly<Record<string, string>>,
): Promise<boolean> {
  if (!configuredScope(slug)) return false;
  const signal = AbortSignal.timeout(LOAD_TIMEOUT_MS);
  try {
    const { active, abi, manifest } = await selectPackage(slug, signal);
    const entries = Object.entries(exports).map(([key, name]) => {
      const plan = installedUiEmbedPlan(active, manifest, abi, slug, key, name);
      return plan ? { url: plan.module, digest: manifest.assets[manifest.embeds[key].file] } : null;
    });
    if (!entries.every((entry) => entry !== null)) return false;
    // The daemon verifies the named asset before returning its digest, even
    // for HEAD. Check the small entry modules without pulling their imports.
    const verified = await Promise.all(entries.map(async ({ url, digest }) => {
      const reply = await globalThis.fetch(url, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store', signal });
      return reply.ok && reply.headers.get('etag') === `W/"sha256-${digest}"`;
    }));
    return verified.every(Boolean);
  } catch {
    return false;
  }
}

type EnableStylesheet = (enabled?: boolean) => void;
const loadedStyles = new Map<string, Promise<EnableStylesheet>>();

function loadStyle(href: string, deadline: AbortSignal, anchor?: Comment): Promise<EnableStylesheet> {
  const pending = loadedStyles.get(href);
  if (pending) return pending;
  const url = new URL(href, document.baseURI).href;
  for (const link of document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')) {
    if (link.href === url && link.sheet) return Promise.resolve(() => {});
  }
  const link = document.createElement('link');
  const loading = new Promise<EnableStylesheet>((resolve, reject) => {
    deadline.throwIfAborted();
    link.rel = 'stylesheet';
    link.href = href;
    // Fetch now, but apply only once the package module actually loaded.
    link.media = 'not all';
    link.fetchPriority = 'high';
    const aborted = () => reject(deadline.reason);
    const settle = () => deadline.removeEventListener('abort', aborted);
    link.onload = () => {
      settle();
      resolve((enabled = true) => { link.media = enabled ? 'all' : 'not all'; });
    };
    link.onerror = () => { settle(); reject(new Error('Installed plugin stylesheet failed')); };
    deadline.addEventListener('abort', aborted, { once: true });
    document.head.insertBefore(link, anchor ?? null);
  }).catch((error) => {
    link.remove();
    loadedStyles.delete(href);
    throw error;
  });
  loadedStyles.set(href, loading);
  return loading;
}

async function loadInstalledExport(
  slug: InstalledPluginUiSlug,
  plan: (selection: PackageSelection) => AssetPlan | null,
  exportName: string,
): Promise<unknown> {
  if (!configuredScope(slug)) return null;
  const deadline = AbortSignal.timeout(LOAD_TIMEOUT_MS);
  try {
    const selection = await selectPackage(slug, deadline);
    const entry = plan(selection);
    if (!entry) return null;
    const styles = selection.styles ??= Promise.all(entry.styles.map((href) => loadStyle(href, deadline))).catch((error) => {
      selection.styles = undefined;
      throw error;
    });
    const packageStyles = entry.packageStyles;
    const coverage = packageStyles && (selection.coverage ??= {
      level: 0,
      active: [],
      // Keep later upgrades at the same position relative to other UI styles.
      anchor: document.head.appendChild(document.createComment('installed UI styles: ' + slug)),
    });
    const upgrade = coverage && packageStyles && packageStyles.level > coverage.level
      ? Promise.all(packageStyles.files.map((href) => loadStyle(href, deadline, coverage.anchor)))
      : null;
    const [module, enableStyles, upgradedStyles] = await Promise.all([
      import(/* @vite-ignore */ entry.module) as Promise<Record<string, unknown>>,
      styles,
      upgrade,
    ]);
    const value = module[exportName];
    if (value == null) return null;
    for (const enable of enableStyles) enable();
    // A concurrent entry may have already applied a superset while this was loading.
    if (upgradedStyles && coverage && packageStyles && packageStyles.level > coverage.level) {
      for (const previous of coverage.active) previous(false);
      for (const enable of upgradedStyles) enable();
      coverage.level = packageStyles.level;
      coverage.active = upgradedStyles;
    }
    return value;
  } catch {
    return null;
  }
}

export async function loadInstalledPluginPage(route: string): Promise<{ default: Component } | null> {
  const slug = installedPluginForRoute(route);
  if (!slug) return null;
  const value = await loadInstalledExport(slug, ({ active, manifest, abi }) => installedUiPlan(active, manifest, abi, route), 'default');
  return typeof value === 'function' ? { default: value as Component } : null;
}

export function loadInstalledPluginEmbed(slug: InstalledPluginUiSlug, key: string, exportName: string): Promise<unknown> {
  return loadInstalledExport(slug, ({ active, manifest, abi }) => installedUiEmbedPlan(active, manifest, abi, slug, key, exportName), exportName);
}
