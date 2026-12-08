import type { RuntimeSession, RuntimeSessionStatus } from '../../../lib/api/types';

export function turnOutcomeOf(status: string, failure?: { class?: string; message?: string } | null): Pick<RuntimeSession, 'last_turn_status' | 'last_error_class'> {
  if (status === 'failed') {
    const cls = failure?.class ?? '';
    const msg = failure?.message ?? '';
    const errorClass = cls === 'usage_limit' || /usage limit|rate.?limit|quota|\b429\b|too many requests/i.test(msg)
      ? 'usage_limit' : cls === 'auth' || /not (?:logged|signed) in|\/login|unauthori[sz]ed|\b401\b|invalid api key/i.test(msg) ? 'auth' : 'provider';
    return { last_turn_status: 'failed', last_error_class: errorClass };
  }
  if (status === 'interrupted' || status === 'cancelled') return { last_turn_status: 'interrupted', last_error_class: null };
  return { last_turn_status: 'completed', last_error_class: null };
}

export function keepOutcome(next: RuntimeSession, prev: RuntimeSession | undefined): RuntimeSession {
  if ('last_turn_status' in next || !prev?.last_turn_status) return next;
  return { ...next, last_turn_status: prev.last_turn_status, last_error_class: prev.last_error_class ?? null };
}

export interface RuntimeStatusObservation {
  status: RuntimeSessionStatus;
  ts: string;
  sequence: number;
  observation: number;
  outcome?: Pick<RuntimeSession, 'last_turn_status' | 'last_error_class'>;
}

export function mergeRuntimeStatus(row: RuntimeSession, live: RuntimeStatusObservation | undefined, observation?: number): RuntimeSession {
  if (!live) return row;
  const liveTime = Date.parse(live.ts);
  const rowTime = Date.parse(row.last_active_at);
  // Date.parse loses the precision that distinguishes a fast child's events.
  // Use its sequence only inside a shared observation. The HTTP row supplies
  // the replay cursor and all fields other than the newer status/outcome.
  const tiedWithNewerLive = liveTime === rowTime && live.observation === observation
    && !!row.meta?.child_of && Number.isSafeInteger(live.sequence) && Number.isSafeInteger(row.last_sequence)
    && row.last_sequence > 0 && live.sequence > row.last_sequence;
  return liveTime > rowTime || tiedWithNewerLive ? { ...row, status: live.status, ...live.outcome } : row;
}
