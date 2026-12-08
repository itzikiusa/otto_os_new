import type { PrSummary, PushTarget, Repo, RepoStatusResp } from './api/types';
import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from './installedPluginUi';
import { GIT_UI_EMBED_EXPORTS, type GitUiEmbedKey } from './installedPluginUiRoutes';

/** Mount the installed embed with the shell’s existing Svelte runtime and stores. */
export async function loadGitUiEmbed<Module extends { default: unknown }>(
  key: Exclude<GitUiEmbedKey, 'gitPush'>,
  bundled: () => Promise<Module>,
): Promise<{ default: Module['default'] }> {
  const installed = await loadInstalledPluginEmbed('git', key, 'default');
  return typeof installed === 'function' ? { default: installed as Module['default'] } : bundled();
}

/** Resolve one of Git's existing action exports through the document's verified selection. */
export async function requireGitUiExport<T>(key: GitUiEmbedKey): Promise<T> {
  const installed = await loadInstalledPluginEmbed('git', key, GIT_UI_EMBED_EXPORTS[key]);
  if (typeof installed !== 'function') throw new InstalledPluginUiRequiredError('git');
  return installed as T;
}


export interface GitCreatePrProps {
  repoId: string;
  initialSource?: string;
  onclose: () => void;
  oncreated: (pr: PrSummary) => void;
}

export interface GitCommitCardProps {
  repo: Repo;
  layout?: 'step' | 'sheet';
  oncommitted?: () => void;
  onopenpr?: (number: number) => void;
  onresolve?: () => void;
}

export type GitPush = (
  repoId: string,
  status: Pick<RepoStatusResp, 'branch' | 'upstream'>,
  onstatus: (status: RepoStatusResp) => void,
  opts?: { forceWithLease?: boolean; target?: PushTarget; skipPreflight?: boolean },
) => Promise<boolean>;
