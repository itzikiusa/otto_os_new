import type { Component } from 'svelte';
import type { RuntimeMentionMenuComponent, RuntimeSessionPort, RuntimeThreadViewProps } from '../lib/runtimeThreadPort';
import { loadInstalledPluginEmbed, loadInstalledPluginPage, verifyInstalledPluginEmbeds } from '../lib/installedPluginUi';
import { THREADS_UI_EMBEDS } from '../lib/installedPluginUiRoutes';

export const strictThreadsPlugin = import.meta.env.VITE_OTTO_STRICT_THREADS_PLUGIN === '1';

export class ThreadsInstallError extends Error {
  constructor() {
    super('Install or update the Threads plugin to use this page.');
  }
}

export async function installedThreadsPage() {
  const page = await loadInstalledPluginPage('threads');
  if (!page) throw new ThreadsInstallError();
  return page;
}

export async function installedRuntimeThreadView() {
  const view = await loadInstalledPluginEmbed('threads', 'runtimeThreadView', THREADS_UI_EMBEDS.runtimeThreadView);
  return typeof view === 'function' ? { default: view as Component<RuntimeThreadViewProps> } : null;
}

export async function installedRuntimeMentionMenu() {
  const menu = await loadInstalledPluginEmbed('threads', 'runtimeMentionMenu', THREADS_UI_EMBEDS.runtimeMentionMenu);
  return typeof menu === 'function' ? { default: menu as RuntimeMentionMenuComponent } : null;
}

export async function installedRuntimeSessionPort() {
  const port = await loadInstalledPluginEmbed('threads', 'ideRuntimeBridge', THREADS_UI_EMBEDS.ideRuntimeBridge);
  if (typeof port !== 'object' || port === null) return null;
  const bridge = port as Partial<RuntimeSessionPort>;
  if (!bridge.runtimeViews || !bridge.threads || typeof bridge.runtimeThreads?.loadOne !== 'function') return null;
  return bridge as RuntimeSessionPort;
}

let readiness: Promise<boolean> | undefined;

/** Check the installed dependency before mounting a strict page. The actual
 * components still load through the shell ports when a conversation opens. */
export async function requireInstalledThreads(): Promise<void> {
  const ready = await (readiness ??= verifyInstalledPluginEmbeds('threads', THREADS_UI_EMBEDS).then((result) => {
    if (!result) readiness = undefined;
    return result;
  }));
  if (!ready) throw new ThreadsInstallError();
}

async function requireLoadedThreads(): Promise<void> {
  const components = await Promise.all([
    installedRuntimeThreadView(),
    installedRuntimeMentionMenu(),
    installedRuntimeSessionPort(),
  ]);
  if (components.some((component) => component === null)) throw new ThreadsInstallError();
}

export async function loadWithInstalledThreads<T>(load: () => Promise<T>): Promise<T | null> {
  try {
    await requireLoadedThreads();
  } catch (error) {
    if (error instanceof ThreadsInstallError) return null;
    throw error;
  }
  return load();
}
