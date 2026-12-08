import { prepareDeepLink, type DeepLinkStore } from '../../lib/deepLinkOpen';
import { ws } from '../../lib/stores/workspace.svelte';

export type RoutedThread = { id: string; draftRequestSeq: number };

/** Resolve the link's workspace while the originating Threads route still owns it. */
export function prepareThreadDeepLink(id: string, ownsRoute: () => boolean, forget?: () => void) {
  const workspace: DeepLinkStore = {
    get currentId() { return ws.currentId; },
    get sessionById() { return ws.sessionById; },
    get threadPanes() { return ws.threadPanes; },
    openSession: ws.openSession.bind(ws),
    select: (id) => ownsRoute() ? ws.select(id, ownsRoute) : Promise.resolve(false),
  };
  return prepareDeepLink(workspace, id, 'thread', forget);
}
