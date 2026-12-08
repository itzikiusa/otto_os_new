import type { FirstPartyPluginChannel } from './api/types/first-party-plugins';
import { installedPluginForRoute, INSTALLED_PLUGIN_UI_ROUTES } from './installedPluginUiRoutes.ts';

export interface FirstPartyProfile {
  compatibility_fallback: boolean;
  choices: Readonly<Record<string, boolean>>;
}

export function firstPartyRoutePolicy(profile: FirstPartyProfile | undefined, route: string): 'compatibility' | 'installed' | 'unavailable' {
  const slug = installedPluginForRoute(route.split(/[/?]/)[0] || 'agents');
  if (!profile || !slug) return 'compatibility';
  const choice = profile.choices[slug];
  if (choice === false || (!profile.compatibility_fallback && choice !== true)) return 'unavailable';
  return profile.compatibility_fallback ? 'compatibility' : 'installed';
}

export function pluginRecoveryRoute(route: string): string | null {
  const slug = installedPluginForRoute(route.split(/[/?]/)[0] || 'agents');
  return slug ? `settings/plugins/otto/${slug}` : null;
}

export function pluginInstallIntent(profile: FirstPartyProfile | undefined, slug: string, channel: FirstPartyPluginChannel): { channel: FirstPartyPluginChannel; select?: true } {
  if (!profile || !Object.hasOwn(INSTALLED_PLUGIN_UI_ROUTES, slug)) return { channel };
  const choice = profile.choices[slug];
  return choice === false || (!profile.compatibility_fallback && choice !== true) ? { channel, select: true } : { channel };
}
