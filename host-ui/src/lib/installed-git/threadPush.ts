import { requireGitUiExport, type GitPush } from '../gitUiPort';
import { toastError } from '../toastError';

export const runPush: GitPush = async (...args) => {
  try {
    const push = await requireGitUiExport<GitPush>('gitPush');
    return await push(...args);
  } catch (error) {
    toastError('Couldn’t push', error);
    return false;
  }
};
