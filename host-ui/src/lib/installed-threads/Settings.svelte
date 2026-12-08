<script lang="ts">
  import type { Component } from 'svelte';
  import LazyMount from '../components/LazyMount.svelte';
  import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from '../installedPluginUi';
  import { lazyComponent } from '../lazy-component.svelte';

  const settings = lazyComponent(async () => {
    const view = await loadInstalledPluginEmbed('threads', 'threadsSettings', 'default');
    if (typeof view !== 'function') throw new InstalledPluginUiRequiredError('threads');
    return { default: view as Component };
  });
</script>

<LazyMount lazy={settings} what="Threads settings" />
