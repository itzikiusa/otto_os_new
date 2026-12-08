import { loadInstalledPluginEmbed } from './installedPluginUi';
import { VAULT_UI_EMBED } from './installedPluginUiRoutes';
import { vaultPort, type VaultPort } from './uiCommands/vaultPort';

let bundled: (() => Promise<{ vault: VaultPort }>) | undefined;

export function registerVaultStore(load: () => Promise<{ vault: VaultPort }>): void {
  bundled = load;
}

/** The standalone page and its hosts must open notes with the same store. */
export async function loadVaultStore(): Promise<VaultPort> {
  const mounted = vaultPort.peek();
  if (mounted) return mounted;
  const store = await loadInstalledPluginEmbed('vault', VAULT_UI_EMBED.key, VAULT_UI_EMBED.export);
  if (store && typeof store === 'object' && 'open' in store && typeof store.open === 'function') {
    return store as VaultPort;
  }
  if (!bundled) throw new Error('Vault is unavailable in this window');
  return (await bundled()).vault;
}
