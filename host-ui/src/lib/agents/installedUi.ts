import { loadInstalledPluginEmbed, loadInstalledPluginPage } from '../installedPluginUi';

declare const __OTTO_UI_ABI_CONFIGURED__: boolean | undefined;
const useInstalledUi = typeof __OTTO_UI_ABI_CONFIGURED__ === 'undefined' || __OTTO_UI_ABI_CONFIGURED__;

type AgentEmbed = 'agentConversation' | 'agentSession' | 'attachIssue' | 'attachProductStory'
  | 'handover' | 'newSession' | 'shareSession';

export async function loadAgentSharePage<Module extends { default: unknown }>(
  fallback: () => Promise<Module>,
): Promise<Module> {
  if (useInstalledUi) {
    const page = await loadInstalledPluginPage('s') as Module | null;
    if (page) return page;
  }
  return fallback();
}

export async function loadAgentEmbed<Module extends { default: unknown }>(
  key: AgentEmbed,
  fallback: () => Promise<Module>,
): Promise<Module> {
  if (useInstalledUi) {
    const component = await loadInstalledPluginEmbed('agents', key, 'default');
    if (typeof component === 'function') return { default: component } as Module;
  }
  return fallback();
}
