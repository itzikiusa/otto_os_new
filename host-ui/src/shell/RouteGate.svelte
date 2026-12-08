<script lang="ts">
  import LazyMount from '../lib/components/LazyMount.svelte';
  import { lazyComponent } from '../lib/lazy-component.svelte';
  const RouteGateContentLazy = lazyComponent(() => import('./RouteGateContent.svelte'));
</script>

<LazyMount lazy={RouteGateContentLazy} what="this page" variant="panel" props={{}} />
