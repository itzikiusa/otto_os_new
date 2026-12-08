import { resolve } from 'node:path';
import type { Plugin } from 'vite';
import { INSTALLED_PLUGIN_ABI_FACADE_ID } from './installed-plugin-abi.ts';

export function collectStaticImports(entry: string, modules: Set<string>, importsOf: (id: string) => readonly string[]): void {
  const pending = [entry];
  for (const id of pending) {
    if (modules.has(id)) continue;
    modules.add(id);
    for (const next of importsOf(id)) pending.push(next);
  }
}

export interface StartupGraphClassification {
  includesHtml: (id: string) => boolean;
  includesChrome: (id: string) => boolean;
  includesPostBarrier: (id: string) => boolean;
  isPreBarrier: (id: string) => boolean;
}

/** Pure graph classifier (testable without Vite): in Wails mode (`wailsShell=true`),
 *  `index.html` imports ONLY the continuity barrier (`wailsMain.ts` -> `wails-continuity/*`
 *  + `wails-native.ts`), while `src/main.ts` loads dynamically after the barrier.
 *  Every module reachable statically from `index.html` is pinned into `preBarrier` and
 *  STRICTLY EXCLUDED from post-barrier split groups so Rolldown can never hoist
 *  application/window reads into the pre-App continuity bootstrap. */
export function classifyStartupGraph(opts: {
  root: string;
  wailsShell: boolean;
  includesFacades: boolean;
  importsOf: (id: string) => readonly string[];
}): StartupGraphClassification {
  const preBarrier = new Set<string>();
  const html = new Set<string>();
  const shell = new Set<string>();
  const entry = resolve(opts.root, 'index.html');
  const mainEntry = resolve(opts.root, 'src/main.ts');
  const shellEntry = resolve(opts.root, 'src/shell/App.svelte');

  if (opts.wailsShell) {
    collectStaticImports(entry, preBarrier, opts.importsOf);
    collectStaticImports(mainEntry, html, opts.importsOf);
    collectStaticImports(shellEntry, shell, opts.importsOf);
    for (const id of preBarrier) {
      html.delete(id);
      shell.delete(id);
    }
  } else if (opts.includesFacades) {
    collectStaticImports(entry, html, opts.importsOf);
    collectStaticImports(shellEntry, shell, opts.importsOf);
  }

  const isPreBarrier = (id: string) => opts.wailsShell && preBarrier.has(id);
  const includesHtml = (id: string) => {
    if (opts.wailsShell) return !preBarrier.has(id) && html.has(id);
    return !opts.includesFacades || html.has(id);
  };
  const includesChrome = (id: string) => {
    if (opts.wailsShell) return !preBarrier.has(id) && (html.has(id) || shell.has(id));
    return !opts.includesFacades || html.has(id) || shell.has(id);
  };
  const includesPostBarrier = (id: string) => !isPreBarrier(id) && (!opts.wailsShell || html.has(id) || shell.has(id));
  return { includesHtml, includesChrome, includesPostBarrier, isPreBarrier };
}

/** ABI facades are separate Rolldown inputs. Keep them out of startup groups. */
export function htmlStartup(wailsShell = process.env.OTTO_WAILS_SHELL === '1') {
  let root = '';
  let state: StartupGraphClassification = {
    includesHtml: () => !wailsShell,
    includesChrome: () => !wailsShell,
    includesPostBarrier: () => !wailsShell,
    isPreBarrier: () => false,
  };
  const plugin: Plugin = {
    name: 'otto-html-startup',
    apply: 'build',
    configResolved(config) {
      root = config.root;
    },
    buildStart() {
      state = {
        includesHtml: () => !wailsShell,
        includesChrome: () => !wailsShell,
        includesPostBarrier: () => !wailsShell,
        isPreBarrier: () => false,
      };
    },
    buildEnd(error) {
      if (error) return;
      const includesFacades = [...this.getModuleIds()].some((id) => id.startsWith(INSTALLED_PLUGIN_ABI_FACADE_ID));
      if (!wailsShell && !includesFacades) return;
      const entry = resolve(root, 'index.html');
      if (!this.getModuleInfo(entry)?.isEntry) this.error('Cannot find the Otto HTML entry for startup splitting.');
      const importsOf = (id: string) => this.getModuleInfo(id)?.importedIds ?? [];
      state = classifyStartupGraph({ root, wailsShell, includesFacades, importsOf });
    },
  };
  return {
    plugin,
    includesHtml: (id: string) => state.includesHtml(id),
    includesChrome: (id: string) => state.includesChrome(id),
    includesPostBarrier: (id: string) => state.includesPostBarrier(id),
    isPreBarrier: (id: string) => state.isPreBarrier(id),
  };
}
