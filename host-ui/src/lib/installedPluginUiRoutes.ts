export const INSTALLED_PLUGIN_UI_ROUTES = {
  agents: ['agents', 's'],
  api: ['api'],
  aws: ['aws'],
  ci: ['ci'],
  containers: ['containers'],
  insights: ['insights'],
  kubernetes: ['kubernetes'],
  mcp: ['mcp'],
  connectors: ['connections', 'database', 'brokers'],
  git: ['git'],
  home: ['home'],
  ide: ['ide', 'workbench'],
  product: ['product'],
  rooms: ['rooms', 'room', 'room-host'],
  'skills-lab': ['skills-eval'],
  threads: ['threads'],
  vault: ['vault'],
  usage: ['usage'],
  browser: ['browser'],
  workflows: ['workflows', 'loops'],
  'personal-agents': ['personal-agents', 'scheduled-tasks'],
} as const satisfies Record<string, readonly string[]>;

export type InstalledPluginUiSlug = keyof typeof INSTALLED_PLUGIN_UI_ROUTES;

export const THREADS_UI_EMBEDS = {
  runtimeThreadView: 'default',
  runtimeMentionMenu: 'default',
  ideRuntimeBridge: 'ideRuntimeBridge',
} as const;

export const PERSONAL_AGENT_EDIT_SHEET = { key: 'personal-agent-edit-sheet', export: 'default' } as const;
export const PERSONAL_AGENT_WATCHDOG_MARKER = { key: 'personal-agent-k8s-watchdog-marker', export: 'K8S_WATCHDOG_MARK' } as const;

const DEPENDENT_PAGE_EMBEDS = {
  workflows: { 'workflow-step-conversation': 'default' },
  'personal-agents': {
    [PERSONAL_AGENT_EDIT_SHEET.key]: PERSONAL_AGENT_EDIT_SHEET.export,
    [PERSONAL_AGENT_WATCHDOG_MARKER.key]: PERSONAL_AGENT_WATCHDOG_MARKER.export,
  },
} as const;

export function requiresInstalledThreads(slug: InstalledPluginUiSlug | undefined): slug is keyof typeof DEPENDENT_PAGE_EMBEDS {
  return slug === 'workflows' || slug === 'personal-agents';
}

export function hasDependentPageEmbeds(slug: InstalledPluginUiSlug, embeds: Record<string, { file: string; export: string }>, assets: Record<string, string>): boolean {
  if (!requiresInstalledThreads(slug)) return true;
  return Object.entries(DEPENDENT_PAGE_EMBEDS[slug]).every(([key, exported]) => {
    const embed = embeds?.[key];
    return embed?.export === exported && embed.file.endsWith('.mjs') && Object.hasOwn(assets, embed.file);
  });
}

export const VAULT_UI_EMBED = { key: 'vaultStore', export: 'vault' } as const;
export const API_UI_EMBED = { key: 'apiPanel', export: 'default' } as const;
export const HOME_UI_EMBED = { key: 'homeNeedsYouLink', export: 'default' } as const;

export const CONNECTORS_UI_EMBEDS = {
  sqlResults: { source: 'modules/database/ResultsGrid.svelte', export: 'default' },
  confirmSqlRun: { source: 'modules/database/destructive-gate.ts', export: 'confirmRun' },
  loadConnectionCommands: { source: 'modules/connections/paletteCommands.ts', export: 'loadConnectionCommands' },
  dbDashboardWidget: { source: 'modules/database/WidgetCard.svelte', export: 'default' },
} as const;
export type ConnectorsUiEmbedKey = keyof typeof CONNECTORS_UI_EMBEDS;

export function isConnectorsUiEmbed(key: string): key is ConnectorsUiEmbedKey {
  return Object.hasOwn(CONNECTORS_UI_EMBEDS, key);
}

export function matchesConnectorsUiEmbed(key: ConnectorsUiEmbedKey, entry: { source: string; export: string } | undefined): boolean {
  const expected = CONNECTORS_UI_EMBEDS[key];
  return entry?.source === expected.source && entry.export === expected.export;
}

export const GIT_UI_EMBED_SOURCES = {
  gitPanel: 'modules/git/GitPanel.svelte',
  gitAccounts: 'modules/git/GitAccounts.svelte',
  createPr: 'modules/git/CreatePr.svelte',
  commitCard: 'modules/git/CommitCard.svelte',
  gitPush: 'modules/git/pushFlow.ts',
} as const;
export type GitUiEmbedKey = keyof typeof GIT_UI_EMBED_SOURCES;

export const GIT_UI_EMBED_EXPORTS = {
  gitPanel: 'default', gitAccounts: 'default', createPr: 'default', commitCard: 'default', gitPush: 'runPush',
} as const satisfies Record<GitUiEmbedKey, string>;

export function matchesGitUiEmbed(key: GitUiEmbedKey, entry: { source: string; export: string } | undefined): boolean {
  return entry?.source === GIT_UI_EMBED_SOURCES[key] && entry.export === GIT_UI_EMBED_EXPORTS[key];
}

const routes = new Map<string, InstalledPluginUiSlug>(Object.entries(INSTALLED_PLUGIN_UI_ROUTES)
  .flatMap(([slug, routes]) => routes.map((route) => [route, slug as InstalledPluginUiSlug] as const)));

export function installedPluginForRoute(route: string): InstalledPluginUiSlug | undefined {
  return routes.get(route);
}

export function hasInstalledPluginRoutes(slug: InstalledPluginUiSlug, routes: Record<string, { export: string }>): boolean {
  const expected = INSTALLED_PLUGIN_UI_ROUTES[slug];
  return Object.keys(routes).length === expected.length
    && expected.every((route) => Object.hasOwn(routes, route) && routes[route].export === 'default');
}
