import * as sessions from './runtime/runtimeThreads.svelte';
import * as menu from './runtime/runtimeMenu';
import * as inbox from './threadInbox.svelte';
import * as navigation from './threadNav.svelte';

// The Agents ABI exposes the existing Threads modules and their singletons.
export const agentsRuntime = { sessions, menu, inbox, navigation };
