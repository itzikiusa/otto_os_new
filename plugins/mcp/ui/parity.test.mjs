import assert from 'node:assert/strict';
import { test } from 'node:test';
import { approvalTriageAction } from './src/modules/mcp/approvalKeys.ts';
import { argsLine, summarySentences } from './src/modules/mcp/mcpHome.ts';
import { homeMember, scopeBody, widens } from './src/modules/mcp/serverScope.ts';

test('approval shortcuts honor the active card, grants, and editable focus', () => {
  const approvals = ['first', 'second'];
  const bounds = { activeCardId: 'second', canDecideId: (id) => id === 'second' };
  assert.deepEqual(approvalTriageAction({ key: 'A' }, approvals, 'first', bounds), { kind: 'approve', id: 'second' });
  assert.equal(approvalTriageAction({ key: 'D' }, approvals, 'first', { ...bounds, canDecideId: () => false }), null);
  assert.equal(approvalTriageAction({ key: 'A', target: { tagName: 'textarea' } }, approvals, 'first', bounds), null);
  assert.deepEqual(approvalTriageAction({ key: 'J' }, approvals, 'first', bounds), { kind: 'select', id: 'second' });
});

test('overview links keep their routes and summarize only the redacted argument preview', () => {
  assert.deepEqual(summarySentences({
    servers: [], tools: [{ enabled: true, mutating: true }], rules: 0, approvalsOn: true, approvals: [], now: 0,
  }).map(({ to }) => to), ['mcp/servers', 'mcp/otto', 'mcp/otto', 'mcp/activity']);
  assert.equal(argsLine({
    tool: 'otto.git_push',
    args_redacted_json: JSON.stringify({ id: '01ARZ3NDEKTSV4RRFFQ69G5FAV', branch: 'feature/topic', payload: { nested: true } }),
  }), 'otto.git_push · branch feature/topic');
});

test('external server scope widens explicitly while configuration stays with its home workspace', () => {
  const home = { all: false, shared: [] };
  const shared = { all: false, shared: ['other'] };
  assert.equal(widens(home, shared), true);
  assert.equal(widens(shared, home), false);
  assert.deepEqual(scopeBody({ all: true, shared: ['other'] }), { all_workspaces: true, shared_workspace_ids: [] });
  assert.equal(homeMember({ workspace_id: 'home' }, 'other', false, [{ id: 'other' }]), false);
});
