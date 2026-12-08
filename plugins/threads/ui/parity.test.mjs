import assert from 'node:assert/strict';
import { test } from 'node:test';
import { phaseAgentThreads } from './src/modules/threads/flows/flowPhaseThreads.ts';
import { inboxOrder } from './src/modules/threads/threadFamilies.ts';

test('an urgent delegated thread lifts its family without losing archived flow workers', () => {
  const root = { id: 'root', last_active_at: '2026-12-04', priority: 5 };
  const child = { id: 'child', parent: 'root', last_active_at: '2026-12-03', priority: 0 };
  const peer = { id: 'peer', last_active_at: '2026-12-05', priority: 2 };
  const flow = { id: 'archived', archived: true, last_active_at: '2026-12-02', priority: 4, meta: { source: 'thread_flow', root_session_id: 'root' } };
  const parentOf = (row) => row.parent ?? row.meta?.root_session_id ?? null;
  assert.deepEqual(inboxOrder([peer, root, child], (row) => row.priority, parentOf)
    .map(({ session, child: nested, kids }) => [session.id, nested, kids]), [
    ['root', false, ['child']], ['child', true, []], ['peer', false, []],
  ]);
  assert.deepEqual(inboxOrder([flow], (row) => row.priority, parentOf)
    .map(({ session, detached }) => [session.id, detached]), [['archived', true]]);
});

test('an overlapping Flow phase links only to the worker identified by the phase title', () => {
  const started = '2026-12-05T12:00:00Z';
  const steps = [
    { id: 'plan', title: 'Plan', started_at: started },
    { id: 'review', title: 'Review', started_at: started },
  ];
  const agents = [
    { session_id: 'root', label: 'Plan · owner', started_at: started },
    { session_id: 'worker', label: 'Review · reviewer', started_at: started },
  ];
  assert.deepEqual([...phaseAgentThreads({ run: { root_session_id: 'root' }, steps, agents })], [['review', 'worker']]);
});
