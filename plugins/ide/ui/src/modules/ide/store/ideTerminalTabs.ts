// Pure helper for pruning stale IDE terminal tabs (local and SSH) whose
// backing sessions were deleted or archived outside the IDE panel.

import type { Session } from '../../../lib/api/types';

export interface IdeTerminalTabEntry {
  id: string;
  label: string;
  kind: 'local' | 'ssh';
  targetKey: string;
  cwd: string;
}

export interface IdeTerminalSessionView {
  id: string;
  archived?: boolean;
}

/** The working directory of a saved terminal that belongs to the current project. */
export function ideTerminalCwdForTarget(
  s: Pick<Session, 'kind' | 'provider' | 'connection_id' | 'cwd' | 'archived' | 'meta'>,
  root: string,
  sshConnectionId: string | null,
  projectRoots: readonly { path: string }[],
): string | null {
  if (s.archived || s.meta?.ide_terminal !== true) return null;
  if (sshConnectionId) {
    if (s.kind !== 'connection' || s.provider !== 'ssh' || s.connection_id !== sshConnectionId || s.meta.ide_root !== root) return null;
    return s.meta.ide_cwd || root;
  }
  if (s.kind !== 'agent' || s.provider !== 'shell') return null;
  const cwd = s.cwd ?? '';
  return cwd === root || projectRoots.some((r) => cwd === r.path || cwd.startsWith(`${r.path}/`)) ? cwd : null;
}

/** Keep a local tab while its session is present and unarchived; keep an SSH
 *  tab while its session is present and unarchived OR still tracked as live
 *  (not killed / not exited) in `statusMap` (e.g. across workspaces or right
 *  after `POST /connections/:id/open` before `session_created` arrives). */
export function pruneIdeTerminalTabs<T extends Pick<IdeTerminalTabEntry, 'id' | 'kind'>>(
  tabs: readonly T[],
  sessions: readonly IdeTerminalSessionView[],
  otherWsSessions: readonly IdeTerminalSessionView[],
  archivedSessions: readonly Pick<IdeTerminalSessionView, 'id'>[],
  statusMap: Readonly<Record<string, string | undefined>>,
): T[] {
  const liveIds = new Set<string>();
  for (let i = 0; i < sessions.length; i++) {
    if (!sessions[i].archived) liveIds.add(sessions[i].id);
  }
  for (let i = 0; i < otherWsSessions.length; i++) {
    if (!otherWsSessions[i].archived) liveIds.add(otherWsSessions[i].id);
  }
  const archivedIds = new Set<string>();
  for (let i = 0; i < archivedSessions.length; i++) {
    archivedIds.add(archivedSessions[i].id);
  }
  return tabs.filter((t) => {
    if (archivedIds.has(t.id)) return false;
    if (liveIds.has(t.id)) return true;
    if (t.kind === 'ssh') {
      const status = statusMap[t.id];
      return status !== undefined && status !== 'exited';
    }
    return false;
  });
}
