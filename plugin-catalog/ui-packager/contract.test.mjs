import assert from 'node:assert/strict';
import { test } from 'node:test';
import { classifyImport, readContract } from './contract.mjs';

const config = {
  plugin: 'rooms',
  owned: ['modules/rooms/', 'shell/RoomsRoute.svelte'],
  host: ['modules/threads/threadMenu.ts'],
  routes: { rooms: 'shell/RoomsRoute.svelte' },
  embeds: { lobby: { source: 'modules/rooms/RoomsPage.svelte', export: 'default', file: 'room-lobby.mjs' } },
  assets: ['docs/rooms.json'],
};

test('canonical entries and embeds resolve to predictable portable files', () => {
  const contract = readContract(config);
  assert.equal(contract.routes.rooms.file, 'rooms.mjs');
  assert.equal(contract.embeds.lobby.file, 'room-lobby.mjs');
  assert.throws(() => readContract({ ...config, routes: { rooms: '../src/page.svelte' } }), /Invalid or duplicate/);
  assert.throws(() => readContract({ ...config, routes: { rooms: 'shell/Layout.svelte' } }), /Invalid or duplicate/);
  assert.throws(() => readContract({ ...config, embeds: { lobby: { ...config.embeds.lobby, export: undefined } } }), /Invalid or duplicate/);
});

test('the import classifier pins shell dependencies without copying unrelated sources', () => {
  const contract = readContract(config);
  const root = '/otto/ui/src';
  const from = `${root}/modules/rooms/RoomPage.svelte`;
  const classify = (specifier) => classifyImport(specifier, from, root, contract, (path) => path.endsWith('.ts'));
  assert.equal(classify('./RoomLobby.svelte'), null);
  assert.deepEqual(classify('../threads/threadMenu'), { id: '@otto/host/modules/threads/threadMenu.ts', path: `${root}/modules/threads/threadMenu.ts` });
  assert.deepEqual(classify('../../lib/router.svelte'), { id: '@otto/host/lib/router.svelte.ts', path: `${root}/lib/router.svelte.ts` });
  assert.deepEqual(classify('../../../../docs/rooms.json?raw'), { asset: 'docs/rooms.json', suffix: '?raw' });
  assert.throws(() => classify('../threads/ThreadPane.svelte'), /Import outside rooms/);
  assert.throws(() => classify('../../../../docs/other.json'), /Import outside rooms/);
});

test('a host-owned singleton inside the feature resolves with or without its extension', () => {
  const contract = readContract({ ...config, externalOwned: ['modules/rooms/window.ts'] });
  const root = '/otto/ui/src';
  const from = `${root}/modules/rooms/Lobby.svelte`;
  const classify = (specifier) => classifyImport(specifier, from, root, contract, (path) => path.endsWith('window.ts'));
  const edge = { id: '@otto/host/modules/rooms/window.ts', path: `${root}/modules/rooms/window.ts` };
  assert.deepEqual(classify('./window'), edge);
  assert.deepEqual(classify('./window.ts'), edge);
});
