<script lang="ts">
  // Notification center bell: lightweight always-mounted unread badge button.
  // The anchored popover (NotificationPanel.svelte) is lazy-loaded on first open
  // so initial shell boot does not pay for the full popover markup, observers,
  // or styles until the user clicks the bell.
  import { untrack } from 'svelte';
  import { confirmer } from '../lib/confirm.svelte';
  import Icon from '../lib/components/Icon.svelte';
  import LazyMount from '../lib/components/LazyMount.svelte';
  import { ctxMenu } from '../lib/contextmenu.svelte';
  import { lazyComponent } from '../lib/lazy-component.svelte';
  import { notifications } from '../lib/stores/notifications.svelte';
  import { ui } from '../lib/stores/ui.svelte';

  const NotificationPanelChunk = lazyComponent(() => import('./NotificationPanel.svelte'));

  let { placement = 'side' }: { placement?: 'side' | 'below' } = $props();

  let open = $state(false);
  let btnEl = $state<HTMLButtonElement | null>(null);

  // Load notices once on mount so the unread badge is current.
  $effect(() => {
    void notifications.ensureLoaded();
  });

  function toggle(): void {
    open = !open;
  }

  function close(restoreFocus = true): void {
    if (!open) return;
    open = false;
    if (restoreFocus) btnEl?.focus();
  }

  $effect(() => {
    if (!open || NotificationPanelChunk.component) return;

    // The phone navigation drawer can already be open underneath the bell.
    const baseModals = untrack(() =>
      btnEl?.closest('[role="dialog"][aria-modal="true"]') ? ui.modalCount : 0,
    );
    function onPendingEscape(e: KeyboardEvent): void {
      if (e.key !== 'Escape' || e.defaultPrevented || !open || NotificationPanelChunk.component) return;
      if (ctxMenu.open || confirmer.open || ui.paletteOpen || ui.modalCount > baseModals) return;
      e.preventDefault();
      e.stopPropagation();
      close();
    }
    // Handle the key ahead of the drawer's Escape listener while the panel loads.
    window.addEventListener('keydown', onPendingEscape, true);
    return () => window.removeEventListener('keydown', onPendingEscape, true);
  });

  const unreadCount = $derived(notifications.unreadRows);
  const badge = $derived(unreadCount > 99 ? '99+' : String(unreadCount));
</script>

<div class="bell-wrap">
  <button
    bind:this={btnEl}
    class="icon-btn bell-btn"
    class:has-unread={unreadCount > 0}
    onclick={toggle}
    aria-label={unreadCount > 0 ? `Notifications, ${unreadCount} unread` : 'Notifications'}
    aria-haspopup="dialog"
    aria-expanded={open}
    title={unreadCount > 0 ? `Notifications, ${unreadCount} unread` : 'Notifications'}
  >
    <Icon name="bell" size={14} />
    {#if unreadCount > 0}
      <span class="count-bubble sev-{notifications.unreadSeverity ?? 'info'}" aria-hidden="true">{badge}</span>
    {/if}
  </button>

  {#if open}
    <LazyMount
      lazy={NotificationPanelChunk}
      what="notifications"
      quiet
      onerror={() => (open = false)}
      props={{ placement, anchorEl: btnEl, onclose: close }}
    />
  {/if}
</div>

<style>
  .bell-wrap { position: relative; display: flex; align-items: center; }
  .bell-btn { position: relative; width: 28px; height: 28px; }
  .bell-btn.has-unread { color: var(--text); }
  /* Coloured by the most severe UNREAD notice: accent for info, then warning / danger. */
  .count-bubble { position: absolute; top: -2px; inset-inline-end: -3px; min-width: 16px; height: 16px; padding: 0 4px; border-radius: var(--radius-m); background: var(--accent-solid); color: var(--accent-contrast); font-size: var(--fs-xs); font-weight: 600; line-height: 16px; text-align: center; box-shadow: 0 0 0 1.5px var(--bg); }
  .count-bubble.sev-warn { background: var(--warning); color: var(--bg); }
  .count-bubble.sev-error { background: var(--danger); color: var(--bg); }
</style>
