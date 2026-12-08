import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

test('packages the room route selector, guest and host views, and start-room modal', () => {
  const { inputs, hostInputs } = JSON.parse(readFileSync(new URL('./source-snapshot.json', import.meta.url)));
  for (const path of [
    'shell/RoomsRoute.svelte',
    'modules/rooms/RoomLobby.svelte',
    'modules/rooms/RoomRecapsPage.svelte',
    'modules/rooms/RoomPage.svelte',
    'modules/rooms/RoomGuest.svelte',
    'modules/rooms/RoomHost.svelte',
    'modules/rooms/StartRoomModal.svelte',
  ]) {
    assert.ok(inputs[path], `${path} must be in the package dependency graph`);
  }
  for (const path of ['modules/rooms/room-access.ts', 'modules/rooms/room-window.ts']) {
    assert.ok(hostInputs[`@otto/host/${path}`], `${path} must come from the host`);
    assert.equal(inputs[path], undefined, `${path} must be shared with other callers`);
  }
});
