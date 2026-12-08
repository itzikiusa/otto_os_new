<script lang="ts">
  import Icon from '../../lib/components/Icon.svelte';
  import Modal from '../../lib/components/Modal.svelte';
  import type { HomeBoxKind } from '../../lib/home/kinds';

  interface KindItem {
    kind: HomeBoxKind;
    icon: string;
    label: string;
    blurb: string;
  }

  let {
    kinds,
    onadd,
    onclose,
  }: {
    kinds: KindItem[];
    onadd: (kind: HomeBoxKind) => void;
    onclose: () => void;
  } = $props();
</script>

<Modal title="Add widget" width={520} {onclose}>
  <div class="kinds">
    {#each kinds as k (k.kind)}
      <button class="kind" onclick={() => onadd(k.kind)}>
        <span class="ki"><Icon name={k.icon} size={16} /></span>
        <span class="kt">
          <b>{k.label}</b>
          <small>{k.blurb}</small>
        </span>
      </button>
    {:else}
      <p class="dim">No widgets are available to your role.</p>
    {/each}
  </div>
</Modal>
