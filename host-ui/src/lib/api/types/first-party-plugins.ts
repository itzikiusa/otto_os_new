/** Schema-1 manifest served by the installed first-party plugin UI route. */
import type { InstalledPluginUiSlug } from '../../installedPluginUiRoutes';

export interface FirstPartyUiEntry {
  file: string;
  export: string;
  source: string;
}

export interface FirstPartyUiActive {
  plugin: string;
  version: string;
  manifest: string;
  ui_manifest?: FirstPartyUiManifest;
}

export interface InstalledUiStylePlan {
  /** Complete alternative stylesheets in order of growing coverage. */
  levels: string[];
  /** Entry module → required coverage. Zero is empty; absent uses full styles. */
  entries: Record<string, number>;
}

export interface FirstPartyUiManifest {
  schema: 1;
  plugin: string;
  routes: Record<string, FirstPartyUiEntry>;
  embeds: Record<string, FirstPartyUiEntry>;
  /** Home's existing workspace read, declared as package ownership metadata. */
  tools?: ['list_workspaces'] | null;
  styles: string[];
  stylePlan?: InstalledUiStylePlan;
  hostModules: string[];
  source: {
    gitHead: string;
    gitBranch: string | null;
    npmLockSha256: string;
    /** Version of the host design CSS contract. Absent for legacy builds. */
    designSdk?: number;
    designInputs: Record<string, string>;
    inputs: Record<string, string>;
    hostInputs: Record<string, string | null>;
  };
  assets: Record<string, string>;
}

export interface InstalledUiAbi {
  schema: 1;
  npmLockSha256: string;
  /** Host-supported design CSS contract, independent of source fingerprints. */
  designSdk?: number;
  designInputs: Record<string, string>;
  hostInputs: Record<string, string | null>;
  styles: string[];
  /** Embeds whose native implementations were excluded by this host build. */
  requiredEmbeds?: Record<string, Pick<FirstPartyUiEntry, 'source' | 'export'>>;
}

export interface InstalledUiHostAbi {
  /** Schema 2 makes older installers refuse strict requirements they cannot check. */
  schema: 1 | 2;
  plugins: Partial<Record<InstalledPluginUiSlug, InstalledUiAbi>>;
}

export type FirstPartyPluginChannel = 'stable' | 'rc';

export interface FirstPartyPluginInstallJob {
  state: 'installing' | 'installed' | 'failed';
  channel: FirstPartyPluginChannel;
  message: string | null;
  selected?: true;
}

export interface FirstPartyPluginCatalogRow {
  slug: string;
  name: string;
  installed_version: string | null;
  installed_channel: FirstPartyPluginChannel | null;
  job: FirstPartyPluginInstallJob | null;
}

export interface FirstPartyPluginCatalog {
  available: boolean;
  reason: string | null;
  plugins: FirstPartyPluginCatalogRow[];
}
