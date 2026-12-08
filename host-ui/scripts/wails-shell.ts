import { createHash } from 'node:crypto';
import { resolve } from 'node:path';
import type { Plugin } from 'vite';

function replaceOnce(source: string, anchor: string, replacement: string): string {
  if (source.split(anchor).length !== 2) {
    throw new Error(`Cannot find the unique Otto Wails build anchor ${JSON.stringify(anchor)}`);
  }
  return source.replace(anchor, replacement);
}

export function wailsShellHtml(html: string): string {
  const pending = replaceOnce(html, '<script src="/theme-boot.js"></script>', '');
  return replaceOnce(pending, '<script type="module" src="/src/main.ts"></script>',
    '<script type="module" src="/src/wailsMain.ts"></script>');
}

export function wailsOwnedApiClient(source: string): string {
  // Apply only to the Wails artifact. The Tauri/browser source is pinned by the
  // installed plugin facades, and its localStorage and alternate host rules stay.
  const bind = 'export function baseUrl(): string {';
  const guard = 'export function setBaseUrl(url: string | null): void {';
  const alternate = '  if (!alt) return;';
  let code = replaceOnce(source, bind,
    bind + '\n  if (location.protocol === \'wails:\') return getOwnedWailsApiOrigin();');
  code = replaceOnce(code, guard, guard + "\n  if (location.protocol === 'wails:') return;");
  code = replaceOnce(code, alternate, "  if (!alt || location.protocol === 'wails:') return;");
  return "import { getOwnedWailsApiOrigin } from '../wails-native.ts';\n" + code;
}

export function wailsWindowIdentity(source: string): string {
  const anchor = "export const windowId: string = fromQuery || fromTauri || 'main';";
  const gcGuard = "  if (windowId !== 'main' || !('__TAURI_INTERNALS__' in window)) return;";
  const gcInvoke =
    "    const { invoke } = await import('@tauri-apps/api/core');\n" +
    "    const live = new Set(await invoke<string[]>('windows_registry'));";
  let code = "import { getOwnedWailsWindowId } from './wails-native.ts';\n" +
    replaceOnce(source, anchor,
      "export const windowId: string = typeof window !== 'undefined' && window.location.protocol === 'wails:'" +
      " ? getOwnedWailsWindowId() : fromQuery || fromTauri || 'main';");
  code = replaceOnce(
    code,
    gcGuard,
    "  const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "  if (windowId !== 'main' || (!('__TAURI_INTERNALS__' in window) && !wailsNative)) return;"
  );
  return replaceOnce(
    code,
    gcInvoke,
    "    const live = new Set(wailsNative\n" +
    "      ? await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<string[]> } }).__OTTO_NATIVE__!.invoke('windows_registry', {})\n" +
    "      : await (await import('@tauri-apps/api/core')).invoke<string[]>('windows_registry'));"
  );
}

export function wailsWindowRoute(source: string): string {
  // Keep ui/src/lib/router.svelte.ts untouched on disk so all 19 pinned
  // package ABI receipts remain byte-identical.
  const winImport = "import { winKey } from './win';";
  const desktopImport = "import { isEmbedded, isNativePane, nativePaneContext } from './desktop';";
  const guard = "const IS_TAURI = typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window && !isEmbedded;";
  const injected = '  const injected = (window as { __OTTO_ROUTE__?: unknown }).__OTTO_ROUTE__;';
  const discard = '  delete (window as { __OTTO_ROUTE__?: unknown }).__OTTO_ROUTE__;';
  const hashCheck = "  const h = window.location.hash;\n  if (h !== '' && h !== '#/' && h !== '#') return null; // explicit route wins";
  const resumedField = '  private resumed: string | null = null;';
  const ctorParse = '      this.resumed = restoreLastRoute();\n      this.parse();';
  const parseEntry = '  private parse(): void {\n    if (this.resumed !== this.currentHash()) this.resumed = null;';
  const rememberAnchor = '  /** Record the current hash as its module\'s resume point';

  let code = replaceOnce(source, winImport, "import { winKey, windowId } from './win';");
  code = replaceOnce(code, desktopImport, "import { isEmbedded, isNativePane, isPopout, nativePaneContext } from './desktop';");
  code = replaceOnce(code, guard,
    guard +
    "\nconst IS_WAILS = typeof window !== 'undefined' && window.location.protocol === 'wails:' && !isEmbedded;" +
    "\nfunction emptyHash(hash: string): boolean { return hash === '' || hash === '#/' || hash === '#'; }");
  code = replaceOnce(code, '  if (!IS_TAURI) return null;', '  if (!IS_TAURI && !IS_WAILS) return null;');
  code = replaceOnce(code, '  if (!IS_TAURI) return;', '  if (!IS_TAURI && !IS_WAILS) return;');
  code = replaceOnce(code, injected,
    '  const injected = IS_WAILS ? undefined : (window as { __OTTO_ROUTE__?: unknown }).__OTTO_ROUTE__;');
  code = replaceOnce(code, discard,
    '  if (!IS_WAILS) delete (window as { __OTTO_ROUTE__?: unknown }).__OTTO_ROUTE__;');
  code = replaceOnce(code, hashCheck,
    '  if (!emptyHash(window.location.hash)) return null; // explicit route wins');
  code = replaceOnce(code, resumedField,
    resumedField + '\n  private acceptsDesktopDefault = false;');
  code = replaceOnce(code, ctorParse,
    ctorParse + "\n      this.acceptsDesktopDefault = (IS_TAURI || IS_WAILS) && windowId === 'main' && !isPopout && !this.resumed && emptyHash(window.location.hash);");
  code = replaceOnce(code, parseEntry,
    '  private parse(): void {\n    this.acceptsDesktopDefault = false;\n    if (this.resumed !== this.currentHash()) this.resumed = null;');
  code = replaceOnce(
    code,
    '      if (isNativePane && nativePaneContext) {',
    '      if (!IS_WAILS && isNativePane && nativePaneContext) {',
  );
  return replaceOnce(code, rememberAnchor,
    "  /** Fill an unused startup route once, after the daemon confirms the profile choice. */\n" +
    "  applyDesktopDefault(route: 'threads' | undefined): void {\n" +
    '    if (!this.acceptsDesktopDefault) return;\n' +
    '    this.acceptsDesktopDefault = false;\n' +
    "    if (route === 'threads' && emptyHash(window.location.hash)) this.replace(route);\n" +
    '  }\n\n' +
    rememberAnchor);
}

export function wailsFirstPartySidebar(source: string): string {
  // Keep ui/src/lib/sidebar.ts untouched on disk so Agents & Threads ABI pins stay intact.
  const scopeVar = 'let moduleScope: ((id: string) => boolean) | null = null;';
  const setScope = 'export function setModuleScope(fn: ((id: string) => boolean) | null): void {\n  moduleScope = fn;\n}';
  const inScope = 'export function inModuleScope(id: string): boolean {\n  return !moduleScope || moduleScope(id);\n}';
  const availReturn = '  return opts.unscoped ? all : all.filter((m) => inModuleScope(m.id));';

  let code = replaceOnce(source, scopeVar,
    scopeVar + '\nlet firstPartyModuleScope: ((id: string) => boolean) | null = null;');
  code = replaceOnce(code, setScope,
    setScope + '\n\nexport function setFirstPartyModuleScope(fn: ((id: string) => boolean) | null): void {\n  firstPartyModuleScope = fn;\n}');
  code = replaceOnce(code, inScope,
    'export function inModuleScope(id: string): boolean {\n  return (!firstPartyModuleScope || firstPartyModuleScope(id)) && (!moduleScope || moduleScope(id));\n}');
  return replaceOnce(code, availReturn,
    '  return all.filter((m) => opts.unscoped ? !firstPartyModuleScope || firstPartyModuleScope(m.id) : inModuleScope(m.id));');
}

export function wailsFirstPartyPages(source: string): string {
  // Keep ui/src/shell/pages.svelte.ts untouched on disk so Agents ABI pin stays intact.
  const routesImport = "import { installedPluginForRoute, requiresInstalledThreads } from '../lib/installedPluginUiRoutes';";
  const initialRoute = "  if (m === '' || (m === 'plugin' && !parts[1])) return light ? LIGHT_HOME : 'agents';";
  const failedMap = 'const failed = new SvelteMap<string, string>();';
  const pageErrorFn = 'export function pageError(key: string): string | undefined {\n  return failed.get(key);\n}';
  const loadPageStart = 'export function loadPage(key: string): Promise<PageComponent> {\n  const hit = resolved.get(key);';
  const pluginLookup = '    const plugin = useInstalledUi ? installedPluginForRoute(key) : undefined;';
  const noLoadGuard = '    if (!load) return Promise.reject(new Error(`no page "${key}"`));';
  const loadConfiguredStart = '    const loadConfigured = async () => {\n      if (strictThreadsPlugin && dependent) {';
  const failedSet = "        failed.set(key, e instanceof ThreadsInstallError || e instanceof InstalledPluginUiRequiredError\n          ? e.message\n          : 'Otto may have been updated in the background. Retry, or reload Otto to pick up the new version.');";

  let code = replaceOnce(source, routesImport,
    routesImport + "\nimport { firstPartyRoutePolicy } from '../lib/firstPartyProfile';");
  code = replaceOnce(code, initialRoute,
    "  if (m === '' || (m === 'plugin' && !parts[1])) {\n" +
    "    const initial = light ? LIGHT_HOME : 'agents';\n" +
    "    return firstPartyRoutePolicy(auth.meta?.first_party_profile, initial) === 'unavailable' ? ROUTE_GATE : initial;\n" +
    '  }\n' +
    "  if (firstPartyRoutePolicy(auth.meta?.first_party_profile, m) === 'unavailable') return ROUTE_GATE;");
  code = replaceOnce(code, failedMap,
    'const failed = new SvelteMap<string, { message: string; installRequired: boolean }>();');
  code = replaceOnce(code, pageErrorFn,
    'export function pageError(key: string): string | undefined {\n  return failed.get(key)?.message;\n}\n\n' +
    'export function pageNeedsPlugin(key: string): boolean {\n  return failed.get(key)?.installRequired ?? false;\n}');
  code = replaceOnce(code, loadPageStart,
    'export function loadPage(key: string): Promise<PageComponent> {\n' +
    '  const policy = firstPartyRoutePolicy(auth.meta?.first_party_profile, key);\n' +
    '  const slug = installedPluginForRoute(key);\n' +
    "  if (policy === 'unavailable' && slug) return Promise.reject(new InstalledPluginUiRequiredError(slug));\n" +
    '  const hit = resolved.get(key);');
  code = replaceOnce(code, pluginLookup, '    const plugin = useInstalledUi ? slug : undefined;');
  code = replaceOnce(code, noLoadGuard, '');
  code = replaceOnce(code, loadConfiguredStart,
    '    const loadConfigured = async () => {\n' +
    "      if (policy === 'installed' && slug) {\n" +
    '        if (requiresInstalledThreads(slug)) await requireInstalledThreads();\n' +
    "        const page = key === 'home' ? (await loadInstalledHomeUi())?.page : await loadInstalledPluginPage(key);\n" +
    '        if (!page) throw new InstalledPluginUiRequiredError(slug);\n' +
    '        return page;\n' +
    '      }\n' +
    '      if (!load) throw new Error(`no page "${key}"`);\n' +
    '      if (strictThreadsPlugin && dependent) {');
  return replaceOnce(code, failedSet,
    '        const installRequired = e instanceof ThreadsInstallError || e instanceof InstalledPluginUiRequiredError;\n' +
    '        failed.set(key, { installRequired, message: installRequired\n' +
    '          ? e.message\n' +
    "          : 'Otto may have been updated in the background. Retry, or reload Otto to pick up the new version.' });");
}

function wailsPrimaryMaintenance(source: string): string {
  const anchor = "scheduleIdle(() => {\n  try {\n    if (localStorage.getItem(RETIRED_VIEW_SWEPT_KEY)";
  return "import { getOwnedWailsWindowId } from './lib/wails-native.ts';\n" +
    replaceOnce(source, anchor, "scheduleIdle(() => {\n  if (getOwnedWailsWindowId() !== 'main') return;" +
      "\n  try {\n    if (localStorage.getItem(RETIRED_VIEW_SWEPT_KEY)");
}

export function wailsDaemonRestart(source: string): string {
  // Keep ui/src/modules/settings/daemonRestart.ts untouched on disk so all 21
  // installed plugin ABI pins stay byte-identical.
  const canAnchor = 'export const canRestartDaemon = isTauri;';
  const invokeAnchor =
    "    const { invoke } = await import('@tauri-apps/api/core');\n" +
    "    await invoke<string>('daemon_restart');";
  let code = replaceOnce(
    source,
    canAnchor,
    "const hasOwnedWailsNative = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "export const canRestartDaemon = isTauri || hasOwnedWailsNative();"
  );
  return replaceOnce(
    code,
    invokeAnchor,
    "    if (hasOwnedWailsNative()) {\n" +
    "      const nativeBridge = (window as { __OTTO_NATIVE__?: { invoke: (cmd: string, args: object) => Promise<unknown> } }).__OTTO_NATIVE__!;\n" +
    "      await nativeBridge.invoke('daemon_restart', {});\n" +
    "    } else {\n" +
    "      const { invoke } = await import('@tauri-apps/api/core');\n" +
    "      await invoke<string>('daemon_restart');\n" +
    "    }"
  );
}

export function wailsDaemonSupervisor(source: string): string {
  // Keep ui/src/modules/desktop/daemonState.ts untouched on disk while wiring
  // existing Go __OTTO_NATIVE__ supervisor commands (bridge/handlers.go:30-35).
  const inTauriAnchor =
    "const inTauri = (): boolean =>\n" +
    "  typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  const invokeAnchor =
    "async function invoke<T>(cmd: string): Promise<T> {\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  return invoke<T>(cmd);\n" +
    "}";
  const onStateAnchor =
    "    if (!inTauri()) return () => {};\n" +
    "    const { listen } = await import('@tauri-apps/api/event');\n" +
    "    return listen<DaemonReport>('otto://daemon-state', (e) => cb(e.payload));";
  let code = replaceOnce(
    source,
    inTauriAnchor,
    "const inOwnedWails = (): boolean =>\n" +
    "  typeof window !== 'undefined' &&\n" +
    "  window.location.protocol === 'wails:' &&\n" +
    "  typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "const inTauri = (): boolean =>\n" +
    "  (typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window) || inOwnedWails();"
  );
  code = replaceOnce(
    code,
    invokeAnchor,
    "async function invoke<T>(cmd: string): Promise<T> {\n" +
    "  if (inOwnedWails()) {\n" +
    "    const nativeBridge = (window as { __OTTO_NATIVE__?: { invoke: (c: string, args: object) => Promise<T> } }).__OTTO_NATIVE__!;\n" +
    "    return nativeBridge.invoke(cmd, {});\n" +
    "  }\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  return invoke<T>(cmd);\n" +
    "}"
  );
  return replaceOnce(
    code,
    onStateAnchor,
    "    if (!inTauri()) return () => {};\n" +
    "    if (inOwnedWails()) {\n" +
    "      const nativeBridge = (window as { __OTTO_NATIVE__?: { listen: (name: string, fn: (payload: DaemonReport) => void) => () => void } }).__OTTO_NATIVE__!;\n" +
    "      return nativeBridge.listen('otto://daemon-state', (payload) => cb(payload));\n" +
    "    }\n" +
    "    const { listen } = await import('@tauri-apps/api/event');\n" +
    "    return listen<DaemonReport>('otto://daemon-state', (e) => cb(e.payload));"
  );
}

export function wailsDockBadge(source: string): string {
  const anchor =
    "    const { invoke } = await import('@tauri-apps/api/core');\n" +
    "    await invoke('set_badge_count', { count });";
  return replaceOnce(
    source,
    anchor,
    "    if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function') {\n" +
    "      await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('set_badge_count', { count });\n" +
    "    } else {\n" +
    "      const { invoke } = await import('@tauri-apps/api/core');\n" +
    "      await invoke('set_badge_count', { count });\n" +
    "    }"
  );
}

export function wailsTrayStatus(source: string): string {
  const anchor =
    "    const { invoke } = await import('@tauri-apps/api/core');\n" +
    "    await invoke('tray_set_status', { running, needsYou });";
  return replaceOnce(
    source,
    anchor,
    "    if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function') {\n" +
    "      await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('tray_set_status', { running, needsYou });\n" +
    "    } else {\n" +
    "      const { invoke } = await import('@tauri-apps/api/core');\n" +
    "      await invoke('tray_set_status', { running, needsYou });\n" +
    "    }"
  );
}

export function wailsSnip(source: string): string {
  const openAnchor =
    "  if (isTauri) {\n" +
    "    try {\n" +
    "      const { invoke } = await import('@tauri-apps/api/core');\n" +
    "      await invoke('open_snip_window', { snipId: id });";
  return replaceOnce(
    source,
    openAnchor,
    "  const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "  if (isTauri || wailsNative) {\n" +
    "    try {\n" +
    "      if (wailsNative) {\n" +
    "        await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('open_snip_window', { snipId: id });\n" +
    "      } else {\n" +
    "        const { invoke } = await import('@tauri-apps/api/core');\n" +
    "        await invoke('open_snip_window', { snipId: id });\n" +
    "      }"
  );
}

export function wailsSnipSettings(source: string): string {
  const impAnchor = "  import { isTauri } from '../../lib/stores/ui.svelte';";
  const getAnchor =
    "        const { invoke } = await import('@tauri-apps/api/core');\n" +
    "        accel = await invoke<string>('snip_get_shortcut');";
  const setAnchor =
    "      const { invoke } = await import('@tauri-apps/api/core');\n" +
    "      await invoke('snip_set_shortcut', { accel: next });";
  let code = replaceOnce(
    source,
    impAnchor,
    "  import { isTauri as isTauriRaw } from '../../lib/stores/ui.svelte';\n" +
    "  const isOwnedWails = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "  const isTauri = isTauriRaw || isOwnedWails;"
  );
  code = replaceOnce(
    code,
    getAnchor,
    "        accel = isOwnedWails\n" +
    "          ? await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<string> } }).__OTTO_NATIVE__!.invoke('snip_get_shortcut', {})\n" +
    "          : await (await import('@tauri-apps/api/core')).invoke<string>('snip_get_shortcut');"
  );
  return replaceOnce(
    code,
    setAnchor,
    "      if (isOwnedWails) {\n" +
    "        await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('snip_set_shortcut', { accel: next });\n" +
    "      } else {\n" +
    "        const { invoke } = await import('@tauri-apps/api/core');\n" +
    "        await invoke('snip_set_shortcut', { accel: next });\n" +
    "      }"
  );
}

export function wailsDesktopBridge(source: string): string {
  const tauriAnchor = "export const isTauri = typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  const closeAnchor =
    "    if (isTauri) {\n" +
    "      const mod = await import('@tauri-apps/api/window');\n" +
    "      await mod.getCurrentWindow().close();";
  const callAnchor =
    "async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  return invoke<T>(cmd, args);\n" +
    "}";
  const evAnchor =
    "  if (!isTauri) return () => {};\n" +
    "  const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');\n" +
    "  return getCurrentWebviewWindow().listen<T>(name, (e) => cb(e.payload));";
  let code = replaceOnce(
    source,
    tauriAnchor,
    "const hasOwnedWailsNative = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "export const isTauri = (typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window) || hasOwnedWailsNative();"
  );
  code = replaceOnce(
    code,
    closeAnchor,
    "    if (hasOwnedWailsNative()) {\n" +
    "      await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('window_close', {});\n" +
    "    } else if (isTauri) {\n" +
    "      const mod = await import('@tauri-apps/api/window');\n" +
    "      await mod.getCurrentWindow().close();"
  );
  code = replaceOnce(
    code,
    callAnchor,
    "async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {\n" +
    "  if (hasOwnedWailsNative()) {\n" +
    "    return (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<T> } }).__OTTO_NATIVE__!.invoke(cmd, args ?? {});\n" +
    "  }\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  return invoke<T>(cmd, args);\n" +
    "}"
  );
  return replaceOnce(
    code,
    evAnchor,
    "  if (!isTauri) return () => {};\n" +
    "  if (hasOwnedWailsNative()) {\n" +
    "    return (window as { __OTTO_NATIVE__?: { listen: (n: string, fn: (p: T) => void) => () => void } }).__OTTO_NATIVE__!.listen(name, (payload) => cb(payload));\n" +
    "  }\n" +
    "  const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');\n" +
    "  return getCurrentWebviewWindow().listen<T>(name, (e) => cb(e.payload));"
  );
}

export function wailsNativePane(source: string): string {
  const invAnchor =
    "async function invoke<T>(command: string, args?: Record<string, unknown>): Promise<T> {\n" +
    "  const api = await import('@tauri-apps/api/core');\n" +
    "  return api.invoke<T>(command, args);\n" +
    "}";
  const lisAnchor =
    "async function listenNative<T>(event: string, receive: (message: T) => void): Promise<() => void> {\n" +
    "  const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n" +
    "  return getCurrentWebview().listen<T>(event, (e) => receive(e.payload));\n" +
    "}";
  let code = replaceOnce(
    source,
    invAnchor,
    "async function invoke<T>(command: string, args?: Record<string, unknown>): Promise<T> {\n" +
    "  if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function') {\n" +
    "    return (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<T> } }).__OTTO_NATIVE__!.invoke(command, args ?? {});\n" +
    "  }\n" +
    "  const api = await import('@tauri-apps/api/core');\n" +
    "  return api.invoke<T>(command, args);\n" +
    "}"
  );
  return replaceOnce(
    code,
    lisAnchor,
    "async function listenNative<T>(event: string, receive: (message: T) => void): Promise<() => void> {\n" +
    "  if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { listen?: unknown } }).__OTTO_NATIVE__?.listen === 'function') {\n" +
    "    return (window as { __OTTO_NATIVE__?: { listen: (n: string, fn: (p: T) => void) => () => void } }).__OTTO_NATIVE__!.listen(event, (payload) => receive(payload));\n" +
    "  }\n" +
    "  const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n" +
    "  return getCurrentWebview().listen<T>(event, (e) => receive(e.payload));\n" +
    "}"
  );
}

export function wailsRoomWindow(source: string): string {
  const anchor =
    "  if (!isTauri) { openRoomTab(roomId); return; }\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  await invoke<string>('open_host_room_window', context);";
  return replaceOnce(
    source,
    anchor,
    "  const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "  if (!isTauri && !wailsNative) { openRoomTab(roomId); return; }\n" +
    "  if (wailsNative) {\n" +
    "    await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<string> } }).__OTTO_NATIVE__!.invoke('open_host_room_window', context);\n" +
    "    return;\n" +
    "  }\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  await invoke<string>('open_host_room_window', context);"
  );
}

export function wailsRoomHost(source: string): string {
  const anchor =
    "      const context = isTauri\n" +
    "        ? await (await import('@tauri-apps/api/core')).invoke<{ origin: string; credential: RoomCredential }>('get_host_room_context')";
  return replaceOnce(
    source,
    anchor,
    "      const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "      const context = wailsNative\n" +
    "        ? await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<{ origin: string; credential: RoomCredential }> } }).__OTTO_NATIVE__!.invoke('get_host_room_context', {})\n" +
    "        : isTauri\n" +
    "        ? await (await import('@tauri-apps/api/core')).invoke<{ origin: string; credential: RoomCredential }>('get_host_room_context')"
  );
}

export function wailsRoomLobby(source: string): string {
  const anchor =
    "      if ('__TAURI_INTERNALS__' in window) {\n" +
    "        const { invoke } = await import('@tauri-apps/api/core');\n" +
    "        const opened = await invoke<string>('open_room_window', {url: invitation.url});";
  return replaceOnce(
    source,
    anchor,
    "      const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
    "      if ('__TAURI_INTERNALS__' in window || wailsNative) {\n" +
    "        const opened = wailsNative\n" +
    "          ? await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<string> } }).__OTTO_NATIVE__!.invoke('open_room_window', {url: invitation.url})\n" +
    "          : await (await import('@tauri-apps/api/core')).invoke<string>('open_room_window', {url: invitation.url});"
  );
}


export function wailsNativeBrowser(source: string): string {
  // The verified Browser façade now owns its native dispatch. Preserve the
  // old guarded transform for builds still using the Tauri-only source.
  const sourceOwned = 'e51f6e55bfaf5db333d965ff8e73baf0d30a0a3ed2528c4ec1ac28d9e6bca024';
  if (createHash('sha256').update(source).digest('hex') === sourceOwned) return source;
  const isTauriLine = "const isTauri = desktopAvailable && !isEmbedded;";
  const callFn = `async function call<T = void>(cmd: string, args?: Record<string, unknown>): Promise<T | undefined> {
  if (!isTauri) return undefined;
  try {
    const { invoke } = await import('@tauri-apps/api/core');
    return await invoke<T>(cmd, args);
  } catch {
    return undefined;
  }
}`;
  const onNewTabAnchor = `      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<string>('otto://browser-new-tab', (e) =>
        cb(e.payload),
      );`;
  const onUrlAnchor = `      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<[string, string]>('otto://browser-url', (e) =>
        cb(e.payload[0], e.payload[1]),
      );`;
  let code = replaceOnce(
    source,
    isTauriLine,
    "const wailsNative = (): { invoke?: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>; listen?: <T>(event: string, cb: (payload: T) => void) => Promise<() => void> | (() => void) } | undefined => (typeof window !== 'undefined' && window.location.protocol === 'wails:' ? (window as unknown as { __OTTO_NATIVE__?: any }).__OTTO_NATIVE__ : undefined);\nconst isTauri = (desktopAvailable || Boolean(wailsNative()?.invoke)) && !isEmbedded;",
  );
  code = replaceOnce(
    code,
    callFn,
    `async function call<T = void>(cmd: string, args?: Record<string, unknown>): Promise<T | undefined> {
  if (!isTauri) return undefined;
  try {
    const native = wailsNative();
    if (native?.invoke) return await native.invoke<T>(cmd, args ?? {});
    const { invoke } = await import('@tauri-apps/api/core');
    return await invoke<T>(cmd, args);
  } catch {
    return undefined;
  }
}`,
  );
  code = replaceOnce(
    code,
    onNewTabAnchor,
    `      const native = wailsNative();
      if (native?.listen) {
        return await native.listen<string | { payload?: string }>('otto://browser-new-tab', (e) => {
          const url = typeof e === 'string' ? e : (e && typeof e === 'object' && typeof e.payload === 'string' ? e.payload : undefined);
          if (typeof url === 'string') cb(url);
        });
      }
      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<string>('otto://browser-new-tab', (e) =>
        cb(e.payload),
      );`,
  );
  return replaceOnce(
    code,
    onUrlAnchor,
    `      const native = wailsNative();
      if (native?.listen) {
        return await native.listen<[string, string] | { payload?: [string, string] }>('otto://browser-url', (e) => {
          const tuple = Array.isArray(e) ? e : (e && typeof e === 'object' && Array.isArray(e.payload) ? e.payload : undefined);
          if (tuple && tuple.length >= 2) cb(tuple[0], tuple[1]);
        });
      }
      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<[string, string]>('otto://browser-url', (e) =>
        cb(e.payload[0], e.payload[1]),
      );`,
  );
}


export function wailsKeepAwakeSettingsGuard(source: string): string {
  const anchor = "{#if isTauri}";
  return replaceOnce(
    source,
    anchor,
    "{#if isTauri && (typeof window === 'undefined' || window.location.protocol !== 'wails:')}",
  );
}

export function wailsClipboardSettingsGuard(source: string): string {
  const effAnchor = "if (isTauri) void load();";
  const tplAnchor =
    '{#if !isTauri}\n    <div class="card clip-card"><span class="row-desc">Clipboard history is available in the Otto desktop app.</span></div>';
  let code = replaceOnce(
    source,
    effAnchor,
    "if (isTauri && (typeof window === 'undefined' || window.location.protocol !== 'wails:')) void load();",
  );
  return replaceOnce(
    code,
    tplAnchor,
    "{#if !isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')}\n" +
      '    <div class="card clip-card"><span class="row-desc">{typeof window !== \'undefined\' && window.location.protocol === \'wails:\' ? \'Clipboard history is not yet available in this desktop shell.\' : \'Clipboard history is available in the Otto desktop app.\'}</span></div>',
  );
}

export function wailsUpdatesSourceAdapter(source: string): string {
  const initAnchor = "  init(toastsHere: boolean): void {\n    if (!isTauri || this.#started) return;\n    this.#started = true;";
  const callAnchor = "async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {";
  let code = replaceOnce(
    source,
    callAnchor,
    "const inWailsHost = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:';\n" +
    "const WAILS_SOURCE_UPDATE_STATE: UpdateState = { phase: 'idle', channel: 'source', current: 'wails' };\n" +
    callAnchor + "\n  if (inWailsHost()) return WAILS_SOURCE_UPDATE_STATE as unknown as T;",
  );
  return replaceOnce(
    code,
    initAnchor,
    "  init(toastsHere: boolean): void {\n" +
    "    if (inWailsHost()) {\n" +
    "      if (this.#started) return;\n" +
    "      this.#started = true;\n" +
    "      this.#toasts = toastsHere;\n" +
    "      this.state = { ...WAILS_SOURCE_UPDATE_STATE };\n" +
    "      return;\n" +
    "    }\n" +
    "    if (!isTauri || this.#started) return;\n" +
    "    this.#started = true;",
  );
}

export function wailsNavigatorCollapseFocus(source: string): string {
  const anchor = "onclick={() => (viewport.navDrawer ? (ui.navDrawerOpen = false) : viewport.isTablet ? viewport.toggleTabletRail(false) : ui.toggleRail())}";
  return replaceOnce(
    source,
    anchor,
    "onclick={() => { if (viewport.navDrawer) { ui.navDrawerOpen = false; } else if (viewport.isTablet) { viewport.toggleTabletRail(false); } else { ui.toggleRail(); queueMicrotask(() => document.querySelector<HTMLElement>('[aria-label=\"Expand sidebar\"]')?.focus({ preventScroll: true })); } }}",
  );
}

export function wailsRailExpandFocus(source: string): string {
  const anchor = "onclick={() => (viewport.isTablet ? viewport.toggleTabletRail(true) : ui.toggleRail())}";
  return replaceOnce(
    source,
    anchor,
    "onclick={() => { if (viewport.isTablet) { viewport.toggleTabletRail(true); } else { ui.toggleRail(); queueMicrotask(() => document.querySelector<HTMLElement>('[aria-label=\"Collapse sidebar\"]')?.focus({ preventScroll: true })); } }}",
  );
}


export function wailsClearBrowsingData(source: string): string {
  const anchor = "  const { invoke } = await import('@tauri-apps/api/core');\n  await invoke('browser_clear_data');";
  return replaceOnce(
    source,
    anchor,
    "  if (typeof window !== 'undefined' && window.location.protocol === 'wails:') {\n" +
    "    const native = (window as unknown as { __OTTO_NATIVE__?: { invoke?: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T> } }).__OTTO_NATIVE__;\n" +
    "    if (!native?.invoke) throw new Error('Wails native bridge unavailable');\n" +
    "    await native.invoke('browser_clear_data', {});\n" +
    "    return;\n" +
    "  }\n" +
    "  const { invoke } = await import('@tauri-apps/api/core');\n" +
    "  await invoke('browser_clear_data');",
  );
}

export function wailsUiIsTauri(source: string): string {
  const anchor = "export const isTauri = typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  return replaceOnce(
    source,
    anchor,
    "const hasOwnedWailsNative = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
      "export const isTauri = (typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window) || hasOwnedWailsNative();",
  );
}

export function wailsNativeZoom(source: string): string {
  const anchor = "  async applyNativeZoom(): Promise<void> {\n    if (!isTauri) return;\n    try {\n      const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n      await getCurrentWebview().setZoom(this.zoom);\n    } catch {";
  return replaceOnce(
    source,
    anchor,
    "  async applyNativeZoom(): Promise<void> {\n" +
    "    if (typeof window !== 'undefined' && window.location.protocol === 'wails:') {\n" +
    "      try {\n" +
    "        const native = (window as unknown as { __OTTO_NATIVE__?: { invoke?: (cmd: string, args?: Record<string, unknown>) => Promise<unknown> } }).__OTTO_NATIVE__;\n" +
    "        if (native?.invoke) await native.invoke('webview_set_zoom', { scale: this.zoom });\n" +
    "      } catch { /* CSS fallback applies */ }\n" +
    "      return;\n" +
    "    }\n" +
    "    if (!isTauri) return;\n" +
    "    try {\n" +
    "      const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n" +
    "      await getCurrentWebview().setZoom(this.zoom);\n" +
    "    } catch {",
  );
}

export function wailsSettingsSections(source: string): string {
  const anchor = "const inDesktopApp = (): boolean => typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  return replaceOnce(
    source,
    anchor,
    "const inDesktopApp = (): boolean => typeof window !== 'undefined' && ('__TAURI_INTERNALS__' in window || (window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function'));",
  );
}

export function wailsPaletteKeepAwakeGuard(source: string): string {
  const anchor =
    "    // ---- palette commands: keep awake (desktop shell, keep_awake.rs) ----\n" +
    "    $effect(() => {\n" +
    "      if (!isTauri) return;";
  return replaceOnce(
    source,
    anchor,
    "    // ---- palette commands: keep awake (desktop shell, keep_awake.rs) ----\n" +
    "    $effect(() => {\n" +
    "      if (!isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')) return;",
  );
}

export function wailsKeepAwakeGuard(source: string): string {
  const callAnchor = "async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {";
  const initAnchor = "  init(): void {\n    if (!isTauri || this.#started) return;";
  let code = replaceOnce(
    source,
    callAnchor,
    "const inWailsHost = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:';\n" +
      callAnchor +
      "\n  if (inWailsHost()) throw new Error('Keep awake is not available in this desktop shell.');",
  );
  return replaceOnce(
    code,
    initAnchor,
    "  init(): void {\n    if (!isTauri || inWailsHost() || this.#started) return;",
  );
}

export function wailsWindowDrag(source: string): string {
  const tauriAnchor = "const isTauri = typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  const dragAnchor =
    "    const mod = await import('@tauri-apps/api/window');\n" +
    "    const win = mod.getCurrentWindow();\n" +
    "    if (e.detail === 2) {\n" +
    "      await win.toggleMaximize();\n" +
    "      return;\n" +
    "    }\n" +
    "    await win.startDragging();";
  let code = replaceOnce(
    source,
    tauriAnchor,
    "const hasOwnedWailsNative = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
      "const isTauri = (typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window) || hasOwnedWailsNative();",
  );
  return replaceOnce(
    code,
    dragAnchor,
    "    if (hasOwnedWailsNative()) {\n" +
      "      const nativeBridge = (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!;\n" +
      "      if (e.detail === 2) {\n" +
      "        await nativeBridge.invoke('window_toggle_maximize', {});\n" +
      "        return;\n" +
      "      }\n" +
      "      await nativeBridge.invoke('window_start_dragging', {});\n" +
      "      return;\n" +
      "    }\n" +
      dragAnchor,
  );
}

export function wailsMenuBridge(source: string): string {
  const anchor =
    "  if (!('__TAURI_INTERNALS__' in window)) return () => {};\n" +
    "  if (isEmbedded) return installUndoKeyGuard();\n" +
    "  try {\n" +
    "    const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n" +
    "    const unlisten = await getCurrentWebview().listen<string>('otto://menu', (e) =>\n" +
    "      handleMenu(e.payload),\n" +
    "    );\n" +
    "    const unguard = installUndoKeyGuard();\n" +
    "    return () => {\n" +
    "      unguard();\n" +
    "      unlisten();\n" +
    "    };";
  return replaceOnce(
    source,
    anchor,
    "  const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { listen?: unknown } }).__OTTO_NATIVE__?.listen === 'function'\n" +
      "    ? (window as { __OTTO_NATIVE__?: { listen: (n: string, fn: (p: unknown) => void) => () => void } }).__OTTO_NATIVE__!\n" +
      "    : undefined;\n" +
      "  if (!('__TAURI_INTERNALS__' in window) && !wailsNative) return () => {};\n" +
      "  if (isEmbedded) return installUndoKeyGuard();\n" +
      "  try {\n" +
      "    if (wailsNative) {\n" +
      "      const unlisten = wailsNative.listen('otto://menu', (e) => {\n" +
      "        const id = typeof e === 'string' ? e : (e && typeof e === 'object' && typeof (e as { payload?: unknown }).payload === 'string' ? (e as { payload: string }).payload : undefined);\n" +
      "        if (typeof id === 'string') handleMenu(id);\n" +
      "      });\n" +
      "      const unguard = installUndoKeyGuard();\n" +
      "      return () => {\n" +
      "        unguard();\n" +
      "        unlisten();\n" +
      "      };\n" +
      "    }\n" +
      "    const { getCurrentWebview } = await import('@tauri-apps/api/webview');\n" +
      "    const unlisten = await getCurrentWebview().listen<string>('otto://menu', (e) =>\n" +
      "      handleMenu(e.payload),\n" +
      "    );\n" +
      "    const unguard = installUndoKeyGuard();\n" +
      "    return () => {\n" +
      "      unguard();\n" +
      "      unlisten();\n" +
      "    };",
  );
}

export function wailsNotificationsBridge(source: string): string {
  const tauriAnchor = "const isTauri = typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;";
  const invokeAnchor = "      const { invoke } = await import('@tauri-apps/api/core');";
  let code = replaceOnce(
    source,
    tauriAnchor,
    "const hasOwnedWailsNative = (): boolean => typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function';\n" +
      "const isTauri = (typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window) || hasOwnedWailsNative();",
  );
  return replaceOnce(
    code,
    invokeAnchor,
    "      const invoke = hasOwnedWailsNative()\n" +
      "        ? <T>(cmd: string, args?: Record<string, unknown>): Promise<T> =>\n" +
      "            (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<T> } }).__OTTO_NATIVE__!.invoke(cmd, args ?? {})\n" +
      "        : (await import('@tauri-apps/api/core')).invoke;",
  );
}

export function wailsSnipEditorBridge(source: string): string {
  const mountAnchor =
    "  onMount(() => {\n" +
    "    if (!isTauri) return;\n" +
    "    let disposed = false;\n" +
    "    let unlisten: (() => void) | undefined;\n" +
    "    void import('@tauri-apps/api/window').then(async ({ getCurrentWindow }) => {";
  const closeAnchor =
    "        const { getCurrentWindow } = await import('@tauri-apps/api/window');\n" +
    "        await getCurrentWindow().close();";
  let code = replaceOnce(
    source,
    mountAnchor,
    "  onMount(() => {\n" +
      "    if (!isTauri) return;\n" +
      "    const wailsNative = typeof window !== 'undefined' && window.location.protocol === 'wails:' &&\n" +
      "      typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown; listen?: unknown } }).__OTTO_NATIVE__?.invoke === 'function' &&\n" +
      "      typeof (window as { __OTTO_NATIVE__?: { listen?: unknown } }).__OTTO_NATIVE__?.listen === 'function'\n" +
      "      ? (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown>; listen: (n: string, fn: (p: unknown) => void) => () => void } }).__OTTO_NATIVE__!\n" +
      "      : undefined;\n" +
      "    if (wailsNative) {\n" +
      "      let disposed = false;\n" +
      "      const stopListen = wailsNative.listen('otto://window-close-requested', (raw) => {\n" +
      "        const payload = raw && typeof raw === 'object' && 'payload' in (raw as Record<string, unknown>) && typeof (raw as { payload?: unknown }).payload === 'object'\n" +
      "          ? (raw as { payload: { requestId?: unknown } }).payload\n" +
      "          : (raw as { requestId?: unknown } | null);\n" +
      "        const requestId = typeof payload?.requestId === 'string' ? payload.requestId : '';\n" +
      "        if (!requestId) return;\n" +
      "        if (allowClose) {\n" +
      "          void wailsNative.invoke('window_close_decide', { requestId, allow: true }).catch(() => {});\n" +
      "          return;\n" +
      "        }\n" +
      "        void approveLeave().then(async (allowed) => {\n" +
      "          if (disposed) {\n" +
      "            void wailsNative.invoke('window_close_decide', { requestId, allow: false }).catch(() => {});\n" +
      "            return;\n" +
      "          }\n" +
      "          if (allowed) allowClose = true;\n" +
      "          try {\n" +
      "            await wailsNative.invoke('window_close_decide', { requestId, allow: Boolean(allowed) });\n" +
      "          } catch (e) {\n" +
      "            allowClose = false;\n" +
      "            toastError('Couldn’t close the editor', e);\n" +
      "          }\n" +
      "        });\n" +
      "      });\n" +
      "      void wailsNative.invoke('window_close_guard', { enabled: true }).catch((e) => toasts.warn('Closing this window won’t ask about unsaved annotations', loadErrorText(e)));\n" +
      "      return () => {\n" +
      "        disposed = true;\n" +
      "        stopListen();\n" +
      "        void wailsNative.invoke('window_close_guard', { enabled: false }).catch(() => {});\n" +
      "      };\n" +
      "    }\n" +
      "    let disposed = false;\n" +
      "    let unlisten: (() => void) | undefined;\n" +
      "    void import('@tauri-apps/api/window').then(async ({ getCurrentWindow }) => {",
  );
  return replaceOnce(
    code,
    closeAnchor,
    "        if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function') {\n" +
      "          await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('window_close', {});\n" +
      "        } else {\n" +
      "          const { getCurrentWindow } = await import('@tauri-apps/api/window');\n" +
      "          await getCurrentWindow().close();\n" +
      "        }",
  );
}

export function wailsExternalOpen(source: string): string {
  const anchor =
    "  if ('__TAURI_INTERNALS__' in window) {\n" +
    "    const { invoke } = await import('@tauri-apps/api/core');\n" +
    "    try {\n" +
    "      await invoke('plugin:opener|open_url', { url: href });\n" +
    "    } catch (e) {\n" +
    "      toastError('Couldn’t open the link', e);\n" +
    "    }\n" +
    "    return;\n" +
    "  }";
  return replaceOnce(
    source,
    anchor,
    "  if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { invoke?: unknown } }).__OTTO_NATIVE__?.invoke === 'function') {\n" +
      "    const path = href.replace(/^(https?:\\/\\/|mailto:)/i, (m) => m.toLowerCase());\n" +
      "    try {\n" +
      "      await (window as { __OTTO_NATIVE__?: { invoke: (c: string, a: object) => Promise<unknown> } }).__OTTO_NATIVE__!.invoke('plugin:shell|open', { path });\n" +
      "    } catch (e) {\n" +
      "      toastError('Couldn’t open the link', e);\n" +
      "    }\n" +
      "    return;\n" +
      "  }\n" +
      anchor,
  );
}

export function wailsTrayHiddenListener(source: string): string {
  const anchor =
    "    if (isTauri) {\n" +
    "      void import('@tauri-apps/api/webviewWindow')\n" +
    "        .then(({ getCurrentWebviewWindow }) => getCurrentWebviewWindow().listen('otto://tray-hidden', onHidden))\n" +
    "        .then((fn) => (disposed ? fn() : (unlistenHidden = fn)))\n" +
    "        .catch(() => {});\n" +
    "    }";
  return replaceOnce(
    source,
    anchor,
    "    if (isTauri) {\n" +
      "      if (typeof window !== 'undefined' && window.location.protocol === 'wails:' && typeof (window as { __OTTO_NATIVE__?: { listen?: unknown } }).__OTTO_NATIVE__?.listen === 'function') {\n" +
      "        const fn = (window as { __OTTO_NATIVE__?: { listen: (n: string, cb: () => void) => () => void } }).__OTTO_NATIVE__!.listen('otto://tray-hidden', onHidden);\n" +
      "        if (disposed) fn(); else unlistenHidden = fn;\n" +
      "      } else {\n" +
      "        void import('@tauri-apps/api/webviewWindow')\n" +
      "          .then(({ getCurrentWebviewWindow }) => getCurrentWebviewWindow().listen('otto://tray-hidden', onHidden))\n" +
      "          .then((fn) => (disposed ? fn() : (unlistenHidden = fn)))\n" +
      "          .catch(() => {});\n" +
      "      }\n" +
      "    }",
  );
}

export function wailsSidePaneLeaveGuard(source: string): string {
  const anchor =
    "  private async allowNativeGuestLeave(): Promise<boolean> {\n" +
    "    const child = this.nativeState?.child;";
  return replaceOnce(
    source,
    anchor,
    "  private async allowNativeGuestLeave(): Promise<boolean> {\n" +
      "    if (typeof window !== 'undefined' && window.location.protocol === 'wails:') return true;\n" +
      "    const child = this.nativeState?.child;",
  );
}

/** A separate opt-in entry and transport variant for the owned Wails fixture. */
export function wailsShellEntry(): Plugin {
  const transforms = new Map<string, (source: string) => string>();
  return {
    name: 'otto-wails-shell-entry',
    enforce: 'pre',
    apply: 'build',
    configResolved(config) {
      transforms.set(resolve(config.root, 'src/lib/api/client.ts'), wailsOwnedApiClient);
      transforms.set(resolve(config.root, 'src/lib/win.ts'), wailsWindowIdentity);
      transforms.set(resolve(config.root, 'src/lib/router.svelte.ts'), wailsWindowRoute);
      transforms.set(resolve(config.root, 'src/lib/sidebar.ts'), wailsFirstPartySidebar);
      transforms.set(resolve(config.root, 'src/shell/pages.svelte.ts'), wailsFirstPartyPages);
      transforms.set(resolve(config.root, 'src/main.ts'), wailsPrimaryMaintenance);
      transforms.set(resolve(config.root, 'src/modules/browser/clearBrowsingData.ts'), wailsClearBrowsingData);
      transforms.set(resolve(config.root, 'src/lib/stores/ui.svelte.ts'), (source) => wailsNativeZoom(wailsUiIsTauri(source)));
      transforms.set(resolve(config.root, 'src/modules/settings/sections.ts'), wailsSettingsSections);
      transforms.set(resolve(config.root, 'src/shell/paletteSources.svelte.ts'), wailsPaletteKeepAwakeGuard);
      transforms.set(resolve(config.root, 'src/lib/keepAwake.svelte.ts'), wailsKeepAwakeGuard);
      transforms.set(resolve(config.root, 'src/lib/windowDrag.ts'), wailsWindowDrag);
      transforms.set(resolve(config.root, 'src/lib/menu.ts'), wailsMenuBridge);
      transforms.set(resolve(config.root, 'src/lib/stores/notifications.svelte.ts'), wailsNotificationsBridge);
      transforms.set(resolve(config.root, 'src/modules/snip/SnipEditor.svelte'), wailsSnipEditorBridge);
      transforms.set(resolve(config.root, 'src/lib/external.ts'), wailsExternalOpen);
      transforms.set(resolve(config.root, 'src/modules/desktop/TrayPage.svelte'), wailsTrayHiddenListener);
      transforms.set(resolve(config.root, 'src/lib/stores/sidePane.svelte.ts'), wailsSidePaneLeaveGuard);
      transforms.set(resolve(config.root, 'src/modules/settings/KeepAwakeSettings.svelte'), wailsKeepAwakeSettingsGuard);
      transforms.set(resolve(config.root, 'src/modules/settings/ClipboardSettings.svelte'), wailsClipboardSettingsGuard);
      transforms.set(resolve(config.root, 'src/lib/stores/updates.svelte.ts'), wailsUpdatesSourceAdapter);
      transforms.set(resolve(config.root, 'src/shell/Navigator.svelte'), wailsNavigatorCollapseFocus);
      transforms.set(resolve(config.root, 'src/shell/Rail.svelte'), wailsRailExpandFocus);
      transforms.set(resolve(config.root, 'src/lib/nativeBrowser.ts'), wailsNativeBrowser);
      transforms.set(resolve(config.root, 'src/modules/settings/daemonRestart.ts'), wailsDaemonRestart);
      transforms.set(resolve(config.root, 'src/modules/desktop/daemonState.ts'), wailsDaemonSupervisor);
      transforms.set(resolve(config.root, 'src/lib/dockBadge.ts'), wailsDockBadge);
      transforms.set(resolve(config.root, 'src/lib/trayStatus.ts'), wailsTrayStatus);
      transforms.set(resolve(config.root, 'src/lib/snip.ts'), wailsSnip);
      transforms.set(resolve(config.root, 'src/modules/settings/SnipSettings.svelte'), wailsSnipSettings);
      transforms.set(resolve(config.root, 'src/lib/desktop.ts'), wailsDesktopBridge);
      transforms.set(resolve(config.root, 'src/lib/nativePane.ts'), wailsNativePane);
      transforms.set(resolve(config.root, 'src/modules/rooms/room-window.ts'), wailsRoomWindow);
      transforms.set(resolve(config.root, 'src/modules/rooms/RoomHost.svelte'), wailsRoomHost);
      transforms.set(resolve(config.root, 'src/modules/rooms/RoomLobby.svelte'), wailsRoomLobby);
    },
    transformIndexHtml: {
      order: 'pre',
      handler: wailsShellHtml,
    },
    transform(code, id) {
      return transforms.get(id)?.(code);
    },
  };
}
