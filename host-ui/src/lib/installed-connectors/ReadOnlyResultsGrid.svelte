<script lang="ts">
  import LazyMount from '../components/LazyMount.svelte';
  import { lazyComponent } from '../lazy-component.svelte';
  import { loadSqlResultsGrid, type SqlResultsGridProps } from '../sqlResultsPort';

  let { mini = false, ...props }: Omit<SqlResultsGridProps, 'connectionId'> & { mini?: boolean } = $props();
  const lazy = lazyComponent(loadSqlResultsGrid);
</script>

<LazyMount {lazy} what="the result grid" variant="panel" props={{ ...props, mini, connectionId: null }} />
