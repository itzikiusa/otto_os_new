import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

test('packages the Agents layouts, conversation preview, and scoped share route', () => {
  const { inputs, hostInputs } = JSON.parse(readFileSync(new URL('./source-snapshot.json', import.meta.url)));
  for (const path of [
    'modules/agents/AgentsPage.svelte',
    'modules/agents/Splits.svelte',
    'modules/agents/SplitNode.svelte',
    'modules/agents/TiledView.svelte',
    'modules/agents/SessionView.svelte',
    'modules/agents/conversation/ConversationView.svelte',
    'modules/agents/conversation/PreviewPanel.svelte',
    'modules/share/SharePage.svelte',
  ]) {
    assert.ok(inputs[path], `${path} must be in the package dependency graph`);
  }
  for (const path of [
    'lib/stores/openfile.svelte.ts',
    'lib/stores/workspace.svelte.ts',
    'shell/pages.svelte.ts',
    'modules/rooms/StartRoomModal.svelte',
  ]) {
    assert.ok(hostInputs[`@otto/host/${path}`], `${path} must come from the host`);
  }
});
