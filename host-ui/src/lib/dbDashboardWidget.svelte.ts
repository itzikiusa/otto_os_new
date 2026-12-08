import type { Component } from 'svelte';
import type { DbWidget } from './api/types';
import { loadConnectorsUiExport } from './installed-connectors/loadEmbed';
import { lazyComponent } from './lazy-component.svelte';

interface DbDashboardWidgetProps {
  widget: DbWidget;
  refreshSecs?: number | null;
  active?: boolean;
}

type WidgetModule = { default: Component<DbDashboardWidgetProps> };
let bundled: (() => Promise<WidgetModule>) | undefined;

export function registerDbDashboardWidget(load: () => Promise<WidgetModule>): void {
  bundled = load;
}

export const dbDashboardWidget = lazyComponent<Component<DbDashboardWidgetProps>>(async () => ({
  default: await loadConnectorsUiExport('dbDashboardWidget', async () => {
    if (!bundled) throw new Error('The dashboard widget is unavailable in this window');
    return (await bundled()).default;
  }),
}));
