/**
 * Sidebar sections, macOS source-list style: every module belongs to exactly
 * one, and the Navigator renders them under collapsible headers (the Rail
 * draws a thin separator between them) — in THIS order by default, or in the
 * user's saved section order (see {@link resolveGroupOrder}). The user's saved
 * module order only ever rearranges modules WITHIN their section. Native pages
 * and runtime plugins can be assigned to another section. Favorites
 * appear in their own section above these groups.
 */
export type SidebarGroupId = 'work' | 'automate' | 'build' | 'infra' | 'insight' | 'plugins';

export interface SidebarGroupDef {
  id: SidebarGroupId;
  label: string;
}

export const SIDEBAR_GROUPS: SidebarGroupDef[] = [
  { id: 'work', label: 'Work' },
  { id: 'automate', label: 'Automate' },
  { id: 'build', label: 'Build' },
  { id: 'infra', label: 'Infrastructure' },
  { id: 'insight', label: 'Insight' },
  { id: 'plugins', label: 'Plugins' },
];

export type SidebarPluginGroups = Partial<Record<string, SidebarGroupId>>;

/** Keep keys consistent with the daemon's runtime plugin IDs. */
export function isSidebarPluginId(id: string): boolean {
  return /^plugin\/[a-z][a-z0-9-]{0,63}$/.test(id);
}

export function isSidebarGroupId(id: unknown): id is SidebarGroupId {
  return SIDEBAR_GROUPS.some((group) => group.id === id);
}

