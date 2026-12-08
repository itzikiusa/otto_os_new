import { registerPersonalAgentWatchdogUi } from '../lib/personalAgentWatchdogUi';

declare const __OTTO_UI_ABI_CONFIGURED__: boolean | undefined;
declare const __OTTO_STRICT_PERSONAL_AGENTS_UI__: boolean | undefined;
const configured = typeof __OTTO_UI_ABI_CONFIGURED__ === 'undefined' || __OTTO_UI_ABI_CONFIGURED__;
const strict = typeof __OTTO_STRICT_PERSONAL_AGENTS_UI__ !== 'undefined' && __OTTO_STRICT_PERSONAL_AGENTS_UI__;

export function registerKubernetesWatchdogUi(): void {
  registerPersonalAgentWatchdogUi(
    configured ? async (load) => (await import('./installedThreads')).loadWithInstalledThreads(load) : undefined,
    strict ? undefined : {
      editSheet: () => import('../modules/personal-agents/AgentEditSheet.svelte'),
      marker: async () => (await import('../modules/personal-agents/templates')).K8S_WATCHDOG_MARK,
    },
  );
}
