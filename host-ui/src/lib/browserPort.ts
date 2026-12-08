// Port for the Browser module's view, for features that host it inside their
// own chrome (Threads' inspector tab). lib/ never imports modules/, and one
// feature never reaches into another, so the shell binds the loader at boot
// (shell/installShell.svelte.ts) and hosts load it through here.
import type { Component } from 'svelte';
import { loadInstalledPluginEmbed, loadInstalledPluginPage } from './installedPluginUi';

type BrowserViewModule = { default: Component<{ embedded?: boolean; targetSessionId?: string | null }> };
let loader: (() => Promise<BrowserViewModule>) | null = null;

export function registerBrowserView(load: () => Promise<BrowserViewModule>): void {
  loader = load;
}

export async function loadBrowserView(): Promise<BrowserViewModule> {
  const installed = await loadInstalledPluginPage('browser');
  if (installed) return { default: installed.default as BrowserViewModule['default'] };
  if (!loader) throw new Error('The browser isn’t available in this window');
  return loader();
}

type BrowserEmbed = 'browserV1' | 'browserV2' | 'browserSettings';

export async function loadBrowserEmbed<Module extends { default: unknown }>(
  key: BrowserEmbed,
  bundled: () => Promise<Module>,
): Promise<{ default: Module['default'] }> {
  const installed = await loadInstalledPluginEmbed('browser', key, 'default');
  return typeof installed === 'function' ? { default: installed as Module['default'] } : bundled();
}
