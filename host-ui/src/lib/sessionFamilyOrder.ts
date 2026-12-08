// Shared session family ordering for Agents. The legacy Threads source stays pinned by older UI packages.
import type { Session } from './api/types';

export interface FamilyRow {
  session: Session;
  /** Nested under its parent. */
  child: boolean;
  /** The ids of the threads nested under this one (all of them, folded or not). */
  kids: string[];
  /** Its parent is not in the list. */
  detached: boolean;
}

/** Sort families together and keep a child reachable when its parent is absent. */
export function inboxOrder(
  list: readonly Session[],
  score: (s: Session) => number,
  parentOf: (s: Session) => string | null,
  folded: (id: string) => boolean = () => false,
  /** Recency (ISO time, newest first): last activity unless the caller knows better. */
  at: (s: Session) => string = (s) => s.last_active_at,
): FamilyRow[] {
  // Each key once per thread, not per comparison: the sidebar's `score` walks
  // the row's whole state, and a sort calls its comparator ~n·log n times.
  const scoreOf = new Map(list.map((s) => [s.id, score(s)] as const));
  const atOf = new Map(list.map((s) => [s.id, at(s)] as const));
  const sorted = [...list].sort((a, b) => scoreOf.get(a.id)! - scoreOf.get(b.id)! || atOf.get(b.id)!.localeCompare(atOf.get(a.id)!));
  const present = new Set(sorted.map((s) => s.id));
  const childrenOf = new Map<string, Session[]>();
  const roots: { s: Session; detached: boolean }[] = [];
  for (const s of sorted) {
    const parentId = parentOf(s);
    if (parentId && parentId !== s.id && present.has(parentId)) {
      const siblings = childrenOf.get(parentId);
      if (siblings) siblings.push(s);
      else childrenOf.set(parentId, [s]);
    } else roots.push({ s, detached: !!parentId && parentId !== s.id });
  }
  // A family sorts by its most urgent member: a parent whose child waits on
  // you rises with it (ties keep the order above — urgency, then recency).
  const rooted = new Set<string>();
  const famScore = (id: string, seen = new Set<string>()): number => {
    if (seen.has(id)) return Number.POSITIVE_INFINITY;
    seen.add(id);
    rooted.add(id);
    let best = scoreOf.get(id) ?? Number.POSITIVE_INFINITY;
    for (const kid of childrenOf.get(id) ?? []) best = Math.min(best, famScore(kid.id, seen));
    return best;
  };
  const rank = new Map(roots.map((r, i) => [r.s.id, i] as const));
  const fam = new Map(roots.map((r) => [r.s.id, famScore(r.s.id)] as const));
  roots.sort((a, b) => fam.get(a.s.id)! - fam.get(b.s.id)! || rank.get(a.s.id)! - rank.get(b.s.id)!);
  const out: FamilyRow[] = [];
  const visit = (s: Session, child: boolean, detached: boolean): void => {
    const kids = childrenOf.get(s.id) ?? [];
    out.push({ session: s, child, kids: kids.map((k) => k.id), detached });
    if (folded(s.id)) return;
    for (const kid of kids) visit(kid, true, false);
  };
  for (const r of roots) visit(r.s, false, r.detached);
  // Malformed cyclic parent links should still leave the sessions reachable.
  for (const s of sorted) if (!rooted.has(s.id)) out.push({ session: s, child: false, kids: [], detached: true });
  return out;
}
