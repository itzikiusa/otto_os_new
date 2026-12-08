<script lang="ts">
  import LazyMount from '../../lib/components/LazyMount.svelte';
  import Modal from '../../lib/components/Modal.svelte';
  import { lazyComponent } from '../../lib/lazy-component.svelte';
  import { harnessLabel } from './threadsHelpers';

  const AccountPicker = lazyComponent(() => import('../../lib/components/AccountPicker.svelte'));

  let { provider, workspaceId, value, onchange, onclose }: {
    provider: 'claude' | 'codex';
    workspaceId: string;
    value: string;
    onchange: (id: string) => void;
    onclose: () => void;
  } = $props();
</script>

<Modal title={`${harnessLabel(provider)} account`} bottom {onclose}>
  <LazyMount lazy={AccountPicker} what="accounts" variant="compact" props={{ provider, workspaceId, value, onchange }} />
</Modal>
