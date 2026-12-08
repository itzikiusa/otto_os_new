// Control the native child webview for each in-app Browser tab.

import { isTauri as desktopAvailable, isEmbedded } from './desktop';
import { getOwnedWailsWindowId } from './wails-native';

interface WailsBrowserBridge {
  invoke<T>(command: string, args?: Record<string, unknown>): Promise<T>;
  listen(name: string, callback: (payload: unknown) => void): () => void;
}

function ownedWailsBrowserBridge(): WailsBrowserBridge | undefined {
  if (typeof window === 'undefined' || isEmbedded || window.top !== window ||
      window.location.origin !== 'wails://wails') return;
  try {
    // The pre-App barrier publishes this context after native authorization.
    getOwnedWailsWindowId();
  } catch {
    return;
  }
  const bridge = (window as Window & { __OTTO_NATIVE__?: WailsBrowserBridge }).__OTTO_NATIVE__;
  if (typeof bridge?.invoke === 'function' && typeof bridge.listen === 'function') return bridge;
}

// Embedded panes use the browser renderer: nested native children would remain
// attached to the old window when the enclosing pane moves.
const isTauri = desktopAvailable && !isEmbedded;

const wailsBrowser = ownedWailsBrowserBridge();
export const nativeBrowserAvailable = isTauri || wailsBrowser !== undefined;

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

async function call<T = void>(cmd: string, args?: Record<string, unknown>): Promise<T | undefined> {
  try {
    if (wailsBrowser) return await wailsBrowser.invoke<T>(cmd, args);
    if (!isTauri) return undefined;
    const { invoke } = await import('@tauri-apps/api/core');
    return await invoke<T>(cmd, args);
  } catch {
    return undefined;
  }
}

export const nativeBrowser = {
  /** Create-or-navigate tab `id`'s webview and position it at `r`. */
  open: (id: string, url: string, r: Rect) => call('browser_open', { id, url, ...r }),
  /** Keep tab `id`'s webview aligned with the panel rect. */
  bounds: (id: string, r: Rect) => call('browser_bounds', { id, ...r }),
  navigate: (id: string, url: string) => call('browser_navigate', { id, url }),
  /** Run `js` in tab `id`'s live webview; resolves with its stringified
   *  result (or undefined without a native bridge or after a dispatch failure). */
  eval: (id: string, js: string) => call<string>('browser_eval', { id, js }),
  reload: (id: string) => call('browser_reload', { id }),
  show: (id: string) => call('browser_show', { id }),
  hide: (id: string) => call('browser_hide', { id }),
  /** Hide every tab's webview (overlay open / panel not visible). */
  hideAll: () => call('browser_hide_all'),
  close: (id: string) => call('browser_close', { id }),
  /** Destroy every tab's webview (panel unmount). */
  closeAll: () => call('browser_close_all'),
  /** Toggle the web inspector (console / network / elements) for tab `id`. */
  devtools: (id: string) => call('browser_devtools', { id }),
  /**
   * Subscribe to new-tab requests — fired when a page inside any tab does
   * `window.open()` / `target=_blank` (the native popup is suppressed). Returns
   * an unlisten function.
   */
  onNewTab: async (cb: (url: string) => void): Promise<() => void> => {
    if (wailsBrowser) {
      return wailsBrowser.listen('otto://browser-new-tab', (url) => {
        if (typeof url === 'string') cb(url);
      });
    }
    if (!isTauri) return () => {};
    try {
      // Per-window listen: the shell emits browser events to the OWNING window
      // only (multi-window) — a global listener would receive every window's.
      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<string>('otto://browser-new-tab', (e) =>
        cb(e.payload),
      );
    } catch {
      return () => {};
    }
  },
  /**
   * Subscribe to per-tab navigation — fired on every committed navigation in a
   * tab (payload `[tabId, url]`), so the address bar tracks in-page link clicks.
   * Replaces polling `url()` (which panics on a not-yet-loaded webview). Returns
   * an unlisten function.
   */
  onUrlChange: async (cb: (id: string, url: string) => void): Promise<() => void> => {
    if (wailsBrowser) {
      return wailsBrowser.listen('otto://browser-url', (payload) => {
        if (Array.isArray(payload) && payload.length === 2 &&
            typeof payload[0] === 'string' && typeof payload[1] === 'string') cb(payload[0], payload[1]);
      });
    }
    if (!isTauri) return () => {};
    try {
      // Per-window listen — same scoping rationale as onNewTab.
      const { getCurrentWebviewWindow } = await import('@tauri-apps/api/webviewWindow');
      return await getCurrentWebviewWindow().listen<[string, string]>('otto://browser-url', (e) =>
        cb(e.payload[0], e.payload[1]),
      );
    } catch {
      return () => {};
    }
  },
};
