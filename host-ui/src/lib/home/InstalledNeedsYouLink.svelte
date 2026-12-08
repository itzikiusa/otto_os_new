<script lang="ts">
  import { loadInstalledHomeUi } from './installedUi';

  let { class: cls }: { class?: string } = $props();
  const selection = loadInstalledHomeUi();
</script>

{#await selection then home}
  {#if home}<home.needsYouLink class={cls} />{/if}
{/await}
