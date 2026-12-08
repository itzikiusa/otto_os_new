<script module lang="ts">
  // Installed UI stays pinned to its selected release for this document.
  // Remember the catalog across Settings navigation until the user reloads.
  const observedVersions = new Map<string, string | null>();
  let reloadAvailable = $state(false);
</script>

<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { api } from '../../lib/api/client';
  import type {
    FirstPartyPluginCatalog, FirstPartyPluginCatalogRow, FirstPartyPluginChannel, FirstPartyPluginInstallJob,
  } from '../../lib/api/types/first-party-plugins';
  import { announceShown } from '../../lib/announce.svelte';
  import EmptyState from '../../lib/components/EmptyState.svelte';
  import LoadState from '../../lib/components/LoadState.svelte';
  import { isEmbedded, isTauri } from '../../lib/desktop';
  import { pluginInstallIntent } from '../../lib/firstPartyProfile';
  import { router } from '../../lib/router.svelte';
  import { auth } from '../../lib/stores/auth.svelte';
  import { loadErrorText } from '../../lib/loadError';
  import { pollWhileVisible } from '../../lib/poll';
  import SectionIntro from './SectionIntro.svelte';

  const route = '/plugin-admin/first-party';
  const desktop = (isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')) && !isEmbedded;
  let catalog = $state<FirstPartyPluginCatalog | null>(null);
  let loading = $state(desktop);
  let loadError = $state('');
  let channels = $state<Record<string, FirstPartyPluginChannel>>({});
  let submitting = $state<string | null>(null);
  let errors = $state<Record<string, string>>({});
  let alive = true;
  let reading = false;
  let controller: AbortController | null = null;
  const installationInProgress = $derived(Boolean(catalog?.plugins.some((plugin) => plugin.job?.state === 'installing')));
  const busy = $derived(submitting !== null || installationInProgress);
  const focusSlug = $derived(router.parts[0] === 'settings' && router.parts[1] === 'plugins' && router.parts[2] === 'otto'
    ? router.parts[3] : undefined);
  const focusedRow = $derived(catalog?.plugins.find((plugin) => plugin.slug === focusSlug)?.slug);

  onMount(() => {
    if (desktop) void refresh();
    return () => {
      alive = false;
      controller?.abort();
    };
  });

  $effect(() => {
    if (!installationInProgress) return;
    const poller = pollWhileVisible(refresh, { ms: 1500, immediate: false });
    return () => poller.stop();
  });

  $effect(() => {
    if (!focusedRow) return;
    const id = `catalog-plugin-${focusedRow}`;
    let current = true;
    void tick().then(() => {
      if (current) document.getElementById(id)?.querySelector<HTMLButtonElement>('.catalog-action')?.focus();
    });
    return () => { current = false; };
  });

  function selectedChannel(plugin: FirstPartyPluginCatalogRow): FirstPartyPluginChannel {
    return channels[plugin.slug] ?? plugin.job?.channel ?? plugin.installed_channel ?? 'stable';
  }

  async function refresh(signal?: AbortSignal): Promise<boolean> {
    if (!alive || reading || !desktop) return false;
    reading = true;
    controller = signal ? null : new AbortController();
    if (!catalog) loading = true;
    try {
      const updated = await api.get<FirstPartyPluginCatalog>(route, signal ?? controller?.signal);
      if (!alive || signal?.aborted) return false;
      for (const plugin of updated.plugins) {
        const previous = observedVersions.get(plugin.slug);
        const version = plugin.installed_version;
        if (previous !== undefined && version && previous !== version && plugin.job?.state === 'installed') {
          reloadAvailable = true;
        }
        if (plugin.job?.selected && auth.meta?.first_party_profile?.choices[plugin.slug] !== true) reloadAvailable = true;
        // The active marker may change before the job reports success.
        if (previous === undefined || plugin.job?.state !== 'installing') {
          observedVersions.set(plugin.slug, version);
        }
      }
      catalog = updated;
      loadError = '';
      return true;
    } catch (error) {
      if (alive && !signal?.aborted) loadError = loadErrorText(error);
      return false;
    } finally {
      reading = false;
      if (alive) loading = false;
    }
  }

  async function install(plugin: FirstPartyPluginCatalogRow): Promise<void> {
    if (busy || !catalog?.available) return;
    const channel = selectedChannel(plugin);
    submitting = plugin.slug;
    delete errors[plugin.slug];
    try {
      const intent = pluginInstallIntent(auth.meta?.first_party_profile, plugin.slug, channel);
      const job = await api.post<FirstPartyPluginInstallJob>(`${route}/${encodeURIComponent(plugin.slug)}/install`, intent);
      if (!alive || !catalog) return;
      catalog = { ...catalog, plugins: catalog.plugins.map((row) => row.slug === plugin.slug ? { ...row, job } : row) };
    } catch (error) {
      if (alive) errors[plugin.slug] = loadErrorText(error);
    } finally {
      if (alive) {
        await refresh();
        submitting = null;
      }
    }
  }

  function actionLabel(plugin: FirstPartyPluginCatalogRow): string {
    if (plugin.job?.state === 'installing' || submitting === plugin.slug) return 'Installing…';
    if (plugin.job?.state === 'failed' && plugin.job.channel === selectedChannel(plugin)) return 'Retry';
    if (pluginInstallIntent(auth.meta?.first_party_profile, plugin.slug, selectedChannel(plugin)).select) return 'Install and enable';
    if (!plugin.installed_version) return 'Install';
    return plugin.installed_channel === selectedChannel(plugin) ? 'Update' : 'Switch channel';
  }
</script>

<SectionIntro>
  Install Otto plugins from the <a href="https://github.com/itzikiusa/otto-plugins" target="_blank" rel="noreferrer">release catalog</a>.
  Stable is the published release channel. RC offers release candidates.
</SectionIntro>

{#if !desktop}
  <SectionIntro>Open Plugins in the Otto desktop app on this Mac to install a release.</SectionIntro>
{:else}
  {#if reloadAvailable}
    <SectionIntro>
      Reload Otto to open the installed plugin release.
      <button class="intro-link" onclick={() => window.location.reload()}>Reload Otto</button>
    </SectionIntro>
  {/if}
  {#if catalog && !catalog.available}
    <EmptyState
      title="Catalog installer unavailable"
      body={catalog.reason ?? 'Check the local catalog installer configuration.'}
      actionLabel="Check again"
      onaction={() => void refresh()}
      actionKind="secondary"
    />
  {:else}
  <LoadState what="the Otto catalog" {loading} error={loadError} empty={!catalog?.plugins.length} rows={4} onretry={() => void refresh()}>
    {#if catalog}
      <ul class="catalog" aria-label="Otto plugins">
        {#each catalog.plugins as plugin (plugin.slug)}
          {@const installing = plugin.job?.state === 'installing' || submitting === plugin.slug}
          {@const message = errors[plugin.slug] ?? plugin.job?.message}
          <li class="catalog-row" id={`catalog-plugin-${plugin.slug}`} data-testid={`catalog-plugin-${plugin.slug}`}
            aria-current={focusedRow === plugin.slug ? 'true' : undefined}>
            <div class="plugin-summary">
              <strong>{plugin.name}</strong>
              <span class="version" dir="ltr">
                {#if plugin.installed_version}
                  {plugin.installed_version} · {plugin.installed_channel === 'rc' ? 'RC' : 'Stable'}
                {:else}
                  Available to install
                {/if}
              </span>
            </div>
            <div class="plugin-actions">
              <select
                class="input catalog-channel"
                aria-label={`${plugin.name} release channel`}
                value={selectedChannel(plugin)}
                onchange={(event) => (channels[plugin.slug] = event.currentTarget.value === 'rc' ? 'rc' : 'stable')}
                disabled={installing}
              >
                <option value="stable">Stable</option>
                <option value="rc">RC</option>
              </select>
              <button
                class="btn small catalog-action"
                aria-label={`${actionLabel(plugin)} ${plugin.name}`}
                onclick={() => void install(plugin)}
                disabled={!catalog.available || busy}
              >{actionLabel(plugin)}</button>
            </div>
            {#if message}
              <p class="failure" use:announceShown={{ text: `${plugin.name}: ${message}`, assertive: true }}>{message}</p>
            {:else if installing}
              <p class="progress" use:announceShown={`Installing ${plugin.name}.`}>Installing {plugin.name} from the {selectedChannel(plugin) === 'rc' ? 'RC' : 'Stable'} channel.</p>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </LoadState>
  {/if}
{/if}

<style>
  .catalog {
    list-style: none;
    margin: 0;
    padding: 0;
    max-width: var(--settings-col);
    border: 1px solid var(--border);
    border-radius: var(--radius-m);
    background: var(--surface);
    overflow: clip;
  }
  .catalog-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: center;
    gap: 6px 14px;
    padding: 10px 14px;
  }
  .catalog-row + .catalog-row { border-top: 1px solid var(--border); }
  .plugin-summary { display: grid; gap: 2px; overflow-wrap: anywhere; }
  .version, .progress { color: var(--text-dim); font-size: var(--fs-s); }
  .plugin-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .catalog-channel, .catalog-action { min-height: 34px; }
  .progress, .failure { grid-column: 1 / -1; margin: 0; }
  .failure { color: var(--danger); font-size: var(--fs-s); overflow-wrap: anywhere; }

  @media (max-width: 640px) {
    .catalog-row { grid-template-columns: minmax(0, 1fr); row-gap: 8px; }
    .catalog-channel, .catalog-action { min-height: 44px; }
    .catalog-channel { font-size: max(16px, var(--fs-s)); }
  }
</style>
