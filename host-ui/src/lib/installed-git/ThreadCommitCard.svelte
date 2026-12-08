<script lang="ts">
  import type { Component } from 'svelte';
  import LoadState from '../components/LoadState.svelte';
  import { requireGitUiExport, type GitCommitCardProps } from '../gitUiPort';
  import { lazyComponent } from '../lazy-component.svelte';

  type Card = Component<GitCommitCardProps>;
  const props: GitCommitCardProps = $props();
  const card = lazyComponent(async () => ({ default: await requireGitUiExport<Card>('commitCard') }));
</script>

{#if card.component}
  <card.component {...props} />
{:else}
  <LoadState what="the commit form" loading={!card.error} empty error={card.error} variant="compact" onretry={card.retry} />
{/if}
