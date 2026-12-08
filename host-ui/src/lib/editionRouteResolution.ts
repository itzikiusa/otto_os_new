import { firstPartyRoutePolicy, pluginRecoveryRoute, type FirstPartyProfile } from './firstPartyProfile.ts';
import { installedPluginForRoute, type InstalledPluginUiSlug } from './installedPluginUiRoutes.ts';

/**
 * Complete strict omission set covering all 20 OTTO_STRICT_INSTALLED_UI packages
 * (+ VITE_OTTO_STRICT_THREADS_PLUGIN=1 for threads = all 21/21 first-party packages).
 */
export const EDITION_STRICT_OMISSION_SLUGS = [
  'ide',
  'api',
  'personal-agents',
  'connectors',
  'git',
  'workflows',
  'vault',
  'product',
  'mcp',
  'ci',
  'browser',
  'aws',
  'home',
  'insights',
  'usage',
  'skills-lab',
  'agents',
  'containers',
  'kubernetes',
  'rooms',
] as const satisfies readonly InstalledPluginUiSlug[];

export type EditionRouteState = 'compatibility' | 'installed_only' | 'disabled';

export interface EditionRouteDecision {
  state: EditionRouteState;
  slug: InstalledPluginUiSlug | null;
  recoveryRoute: string | null;
  disabledMessage: string | null;
}

/**
 * Deterministic edition-aware route resolution with explicit disabled/fallback behavior:
 * - 'disabled': active edition disabled or did not select the plugin -> do not fetch/load
 *   the route or fall back silently; surface deterministic recovery guidance to Otto catalog.
 * - 'installed_only': active edition selected the plugin with compatibility_fallback=false ->
 *   resolve via installed package (omitted entries throw InstalledPluginUiRequiredError if absent).
 * - 'compatibility': built-in route (settings/help/walkthroughs) or legacy compatibility profile ->
 *   prefer installed package when compatible, else retain built-in fallback.
 */
export function resolveEditionRoute(
  profile: FirstPartyProfile | undefined,
  route: string,
): EditionRouteDecision {
  const slug = installedPluginForRoute(route.split(/[/?]/)[0] || 'agents') ?? null;
  const recoveryRoute = slug ? pluginRecoveryRoute(route) : null;
  const policy = firstPartyRoutePolicy(profile, route);
  if (policy === 'unavailable' && slug) {
    return {
      state: 'disabled',
      slug,
      recoveryRoute,
      disabledMessage: `The ${slug} plugin is not enabled in your current edition. Enable or install it from Settings → Plugins → Otto.`,
    };
  }
  if (policy === 'installed' && slug) {
    return { state: 'installed_only', slug, recoveryRoute, disabledMessage: null };
  }
  return { state: 'compatibility', slug, recoveryRoute, disabledMessage: null };
}

/** Exclude edition-disabled routes from background idle prefetch so disabled plugins are never probed. */
export function filterEditionPrefetchKeys(
  profile: FirstPartyProfile | undefined,
  keys: readonly string[],
): string[] {
  if (!profile) return [...keys];
  return keys.filter((key) => resolveEditionRoute(profile, key).state !== 'disabled');
}

/** Map a right-panel key to its owning first-party route, or null for built-in panels. */
export function panelPluginRoute(panelKey: string): string | null {
  if (panelKey === 'browserV1' || panelKey === 'browserV2' || panelKey === 'browser') return 'browser';
  if (panelKey === 'api') return 'api';
  if (panelKey === 'git') return 'git';
  return null;
}

/** Resolve edition policy for a right-panel tab without mutating saved tab/panel state. */
export function resolveEditionPanel(
  profile: FirstPartyProfile | undefined,
  panelKey: string,
): EditionRouteDecision | null {
  const route = panelPluginRoute(panelKey);
  return route ? resolveEditionRoute(profile, route) : null;
}

/** Suppress a desktop startup default route when the active edition disables its plugin. */
export function resolveEditionStartupDefault<T extends string>(
  profile: FirstPartyProfile | undefined,
  defaultRoute: T | undefined,
): T | undefined {
  if (!defaultRoute) return undefined;
  return resolveEditionRoute(profile, defaultRoute).state === 'disabled' ? undefined : defaultRoute;
}
