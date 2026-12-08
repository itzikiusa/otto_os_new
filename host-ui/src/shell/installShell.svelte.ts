// The shell's one-shot global installers (architecture-2-05), installed once
// from App.svelte's onMount instead of as loose `$effect`s in the app root —
// where one stray reactive read used to re-run boot code (c14b1d5e). Returns
// one teardown for all of them (sign-out unmounts the shell).

import { badgeWriter, tauriBadgeSink } from '../lib/dockBadge';
import { tauriTrayStatusSink, trayStatusCounts, trayStatusWriter } from '../lib/trayStatus';
import { isEmbedded } from '../lib/desktop';
import { isTauri, ui } from '../lib/stores/ui.svelte';
import { auth } from '../lib/stores/auth.svelte';
import { notifications } from '../lib/stores/notifications.svelte';
import { availableModules } from '../lib/sidebar';
import { untrack } from 'svelte';
import { router } from '../lib/router.svelte';
import { lsGet, lsSet } from '../lib/storage';
import { LIGHT_HOME, lightMode } from '../lib/lightMode.svelte';
import { preloadRoute } from './pages.svelte';
import { checkOpenTabs } from './openTabsCheck';
import { LS_WS_RECENT, noteRecent, parseRecent } from './workspaceSwitch';
import { ws } from '../lib/stores/workspace.svelte';
import { triage } from './triage.svelte';
import { barStore } from '../lib/stores/bar.svelte';
import { keepAwake } from '../lib/keepAwake.svelte';
import { whenIdle } from '../lib/lazy-component.svelte';
import type { PaletteDeps } from './paletteSources.svelte';
import { registerBrowserView } from '../lib/browserPort';
import { registerVaultStore } from '../lib/vaultStorePort';
import { registerDbDashboardWidget } from '../lib/dbDashboardWidget.svelte';
import { registerSqlResults } from '../lib/sqlResultsPort';
import { InstalledPluginUiRequiredError } from '../lib/installedPluginUi';
import { loadConnectorsUiExport } from '../lib/installed-connectors/loadEmbed';
import { toastError } from '../lib/toastError';
import { loadAgentEmbed } from '../lib/agents/installedUi';
import {
  installedRuntimeMentionMenu,
  installedRuntimeSessionPort,
  installedRuntimeThreadView,
  ThreadsInstallError,
} from './installedThreads';
import {
  registerIdeRuntimeBridge,
  registerPtyConversationView,
  registerRuntimeMentionMenu,
  registerRuntimeThreadView,
} from '../lib/runtimeThreadPort';

// Hosts that embed the Browser view (Threads' inspector) load it through the port.
registerBrowserView(() => import('../modules/browser/BrowserView.svelte'));
registerVaultStore(() => import('../modules/vault/vault.svelte'));
registerDbDashboardWidget(() => import('../modules/database/WidgetCard.svelte'));
// Hosts that embed one Threads conversation (Personal Agents, IDE Agent dock).
registerRuntimeThreadView(async () => {
  const view = await installedRuntimeThreadView();
  if (view) return view;
  if (import.meta.env.VITE_OTTO_STRICT_THREADS_PLUGIN === '1') throw new ThreadsInstallError();
  return import('../modules/threads/runtime/EmbeddedRuntimeThread.svelte');
});
registerPtyConversationView(() => loadAgentEmbed(
  'agentConversation',
  () => import('../modules/agents/conversation/ConversationView.svelte'),
));
registerRuntimeMentionMenu(async () => {
  const menu = await installedRuntimeMentionMenu();
  if (menu) return menu;
  if (import.meta.env.VITE_OTTO_STRICT_THREADS_PLUGIN === '1') throw new ThreadsInstallError();
  return import('../modules/threads/runtime/RuntimeMentionMenu.svelte');
});
registerIdeRuntimeBridge(async () => {
  const port = await installedRuntimeSessionPort();
  if (port) return port;
  if (import.meta.env.VITE_OTTO_STRICT_THREADS_PLUGIN === '1') throw new ThreadsInstallError();
  return (await import('../modules/threads/runtime/ideRuntimeBridge.svelte')).ideRuntimeBridge;
});
// Hosts that run SQL outside the DB Explorer (the IDE's .sql files): its grid and pre-run confirm.
registerSqlResults(
  async () => ({
    default: await loadConnectorsUiExport('sqlResults', async () => (await import('../modules/database/ResultsGrid.svelte')).default),
  }),
  async () => {
    try {
      return await loadConnectorsUiExport('confirmSqlRun', async () => (await import('../modules/database/destructive-gate.ts')).confirmRun);
    } catch (error) {
      if (!(error instanceof InstalledPluginUiRequiredError)) throw error;
      return async () => {
        toastError('SQL was not run', error);
        return false;
      };
    }
  },
);

export function installShell(deps: PaletteDeps): () => void {
  // Preserve keepAwake startup initialization even while paletteSources is deferred.
  if (isTauri && !isEmbedded) keepAwake.init();
  let stopPaletteImpl: (() => void) | null = null;
  let paletteDisposed = false;
  let paletteLoading = false;
  const ensurePaletteSources = (): void => {
    if (paletteDisposed || stopPaletteImpl || paletteLoading) return;
    paletteLoading = true;
    void import('./paletteSources.svelte')
      .then(({ installPaletteSources }) => {
        if (paletteDisposed) return;
        stopPaletteImpl = installPaletteSources(deps);
      })
      .catch(() => {
        paletteLoading = false;
      });
  };
  const cancelIdlePalette = whenIdle(ensurePaletteSources);
  const stopPalette = $effect.root(() => {
    $effect(() => {
      if (ui.paletteOpen || barStore.focusTick > 0) ensurePaletteSources();
    });
    return () => {
      paletteDisposed = true;
      cancelIdlePalette();
      stopPaletteImpl?.();
      stopPaletteImpl = null;
    };
  });
  const stopBadge = $effect.root(() => {
    // Dock badge = sessions waiting on you (A1). Once per window; the shell
    // command itself only honours the main window. Unmount (sign-out) → 0.
    if (!isTauri || isEmbedded) return;
    const badge = badgeWriter(tauriBadgeSink);
    $effect(() => badge.set(ws.needsYouCount));
    return () => badge.flush(0);
  });
  const stopTrayStatus = $effect.root(() => {
    // Menu-bar glyph & tooltip: driven from the primary app window so the
    // tray popover WebView stays unbuilt until first click. Unmount → (0, 0).
    if (!isTauri || isEmbedded) return;
    const status = trayStatusWriter(tauriTrayStatusSink);
    $effect(() => {
      if (auth.phase !== 'ready') return;
      const counts = trayStatusCounts({
        running: ws.workingCount + ws.threadsWorkingCount,
        notices: notifications.notices,
        approvalsCount: triage.approvals.length,
      });
      status.set(counts.running, counts.needsYou);
    });
    return () => status.flush(0, 0);
  });
  const stopKnown = $effect.root(() => {
    // A sidebar module counts as "known" only once this user can open it, so
    // one granted later is still placed and surfaced like a new one.
    $effect(() => {
      if (auth.phase !== 'ready' || !auth.me || auth.capabilitiesError) return;
      // Unscoped: the phone's light version must not make the other modules
      // look "new" (and re-surface ones the person hid) when it is switched off.
      const ids = availableModules((f) => auth.can(f, 'view'), [], { unscoped: true }).map((m) => m.id);
      untrack(() => ui.noteSidebarAvailable(ids));
    });
  });
  // The phone's light version lands on Threads (lib/lightMode.svelte.ts): the
  // bare route (opening the app, a home-screen launch) would be Agents.
  const stopLight = $effect.root(() => {
    $effect(() => {
      if (lightMode.active && router.parts.length === 0) untrack(() => router.replace(LIGHT_HOME));
    });
    // Switching changes the page the SAME route shows ("Open the full app" on
    // the gate): no navigation runs, so the router's prepare hook never loads
    // that page's chunk — load it here (a page already in is a no-op).
    $effect(() => {
      void lightMode.active;
      untrack(() => void preloadRoute(router.parts));
    });
  });
  // Per workspace: the modules' resume points (router) and the switcher's
  // recently used list (workspaceSwitch.ts).
  const stopRecent = $effect.root(() => {
    $effect(() => {
      if (!ws.listSettled) return;
      const id = ws.currentId;
      untrack(() => {
        router.setResumeScope(id);
        if (id) lsSet(LS_WS_RECENT, JSON.stringify(noteRecent(parseRecent(lsGet(LS_WS_RECENT)), id)));
      });
    });
  });
  // Tabs whose session is gone close when the window comes back (tabSweep.ts).
  const onReturn = (): void => {
    if (document.visibilityState === 'visible') checkOpenTabs();
  };
  window.addEventListener('focus', onReturn);
  document.addEventListener('visibilitychange', onReturn);
  return () => {
    window.removeEventListener('focus', onReturn);
    document.removeEventListener('visibilitychange', onReturn);
    stopRecent();
    stopLight();
    stopKnown();
    stopTrayStatus();
    stopBadge();
    stopPalette();
  };
}
