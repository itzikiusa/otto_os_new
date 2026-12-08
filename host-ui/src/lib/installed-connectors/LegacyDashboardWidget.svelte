<script lang="ts">
  import type { DbWidget } from '../api/types';
  import LazyMount from '../components/LazyMount.svelte';
  import { dbDashboardWidget } from '../dbDashboardWidget.svelte';

  let props: {
    widget: DbWidget;
    refreshSecs?: number | null;
    onedit?: (widget: DbWidget) => void;
    active?: boolean;
  } = $props();
</script>

<LazyMount lazy={dbDashboardWidget} what="dashboard widget" variant="compact" {props} />
