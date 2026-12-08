<script lang="ts">
  import { untrack, type Component } from 'svelte';
  import { lazyComponent } from '../lazy-component.svelte';
  import { requireGitUiExport, type GitCreatePrProps } from '../gitUiPort';
  import { toasts } from '../toast.svelte';

  type Sheet = Component<GitCreatePrProps>;
  const props: GitCreatePrProps = $props();
  const sheet = lazyComponent(async () => ({ default: await requireGitUiExport<Sheet>('createPr') }));

  $effect(() => {
    if (!sheet.error) return;
    toasts.error('Couldn’t open Create PR', sheet.error);
    untrack(props.onclose);
  });
</script>

{#if sheet.component}
  <sheet.component {...props} />
{/if}
