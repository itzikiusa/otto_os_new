import type { Component } from 'svelte';
import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from './installedPluginUi';
import { PERSONAL_AGENT_EDIT_SHEET, PERSONAL_AGENT_WATCHDOG_MARKER } from './installedPluginUiRoutes';

const slug = 'personal-agents';

type EditSheetModule = { default: Component<{
  agent: null;
  template: 'k8s-watchdog';
  onclose: () => void;
}> };

interface BundledWatchdogUi {
  editSheet: () => Promise<EditSheetModule>;
  marker: () => Promise<string>;
}

type RequireThreads = (load: () => Promise<unknown>) => Promise<unknown>;
let loadWithThreads: RequireThreads | undefined;
let bundled: BundledWatchdogUi | undefined;

export function registerPersonalAgentWatchdogUi(
  requireThreads: RequireThreads | undefined,
  native?: BundledWatchdogUi,
): void {
  loadWithThreads = requireThreads;
  bundled = native;
}

function loadInstalledWatchdogEmbed(entry: { key: string; export: string }): Promise<unknown> {
  return loadWithThreads?.(() => loadInstalledPluginEmbed(slug, entry.key, entry.export)) ?? Promise.resolve(null);
}

export async function loadWatchdogEditSheet(): Promise<EditSheetModule> {
  const editor = await loadInstalledWatchdogEmbed(PERSONAL_AGENT_EDIT_SHEET);
  if (typeof editor === 'function') return { default: editor as EditSheetModule['default'] };
  if (!bundled) throw new InstalledPluginUiRequiredError(slug);
  return bundled.editSheet();
}

export async function loadWatchdogMarker(): Promise<string> {
  const marker = await loadInstalledWatchdogEmbed(PERSONAL_AGENT_WATCHDOG_MARKER);
  if (typeof marker === 'string' && marker.length) return marker;
  if (!bundled) throw new InstalledPluginUiRequiredError(slug);
  return bundled.marker();
}
