import type { Component } from 'svelte';
import firstPartyPreview from 'virtual:otto-first-party-preview';
import {
  loadInstalledPluginEmbed,
  loadInstalledPluginPage,
} from '../installedPluginUi';
import { HOME_UI_EMBED } from '../installedPluginUiRoutes';

interface InstalledHomeUi {
  page: { default: Component };
  needsYouLink: Component<{ class?: string }>;
}

let selection: Promise<InstalledHomeUi | null> | undefined;

/** Home and the MCP inbox link must choose one Today store per document. */
export function loadInstalledHomeUi(): Promise<InstalledHomeUi | null> {
  if (firstPartyPreview.home) return Promise.resolve(null);
  return selection ??= (async () => {
    const needsYouLink = await loadInstalledPluginEmbed('home', HOME_UI_EMBED.key, HOME_UI_EMBED.export);
    if (typeof needsYouLink !== 'function') return null;
    // Importing the page binds its layout store. Verify the inbox entry first
    // so a broken embed cannot bind a layout that the shell will not mount.
    const page = await loadInstalledPluginPage('home');
    return page ? { page, needsYouLink: needsYouLink as InstalledHomeUi['needsYouLink'] } : null;
  })();
}
