import { loadInstalledPluginEmbed } from '../installedPluginUi';
import { CONNECTORS_UI_EMBEDS, type ConnectorsUiEmbedKey } from '../installedPluginUiRoutes';

/** Bind the host consumer to the same verified Connectors version as its routes. */
export async function loadConnectorsUiExport<T>(key: ConnectorsUiEmbedKey, bundled: () => Promise<T>): Promise<T> {
  const installed = await loadInstalledPluginEmbed('connectors', key, CONNECTORS_UI_EMBEDS[key].export);
  return typeof installed === 'function' ? installed as T : bundled();
}
