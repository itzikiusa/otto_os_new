import { SvelteMap } from 'svelte/reactivity';

export type AccountProvider = 'claude' | 'codex';
// Account choices are transient and belong to the signed-in user's draft.
export const draftAccounts = new SvelteMap<string, Partial<Record<AccountProvider, string>>>();
