import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync, realpathSync } from 'node:fs';
import { dirname, relative, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { EDITION_STRICT_OMISSION_SLUGS } from '../src/lib/editionRouteResolution.ts';
import {
  INSTALLED_PLUGIN_ABI_FACADE_ID,
  installedPluginAbi,
  tauriPeerFacadeSource,
} from './installed-plugin-abi.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');
const MANIFEST_MAP_PATH = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const TAURI_CORE_URL = pathToFileURL(resolve(UI_DIR, 'node_modules/@tauri-apps/api/core.js')).href;
const TAURI_EVENT_URL = pathToFileURL(resolve(UI_DIR, 'node_modules/@tauri-apps/api/event.js')).href;
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');
const facadeKey = (specifier) => createHash('sha256').update(specifier).digest('hex').slice(0, 16);

function withStrictAll21Env(manifests, fn, { wailsShell = true } = {}) {
  const saved = {};
  const setEnv = (k, v) => {
    saved[k] = process.env[k];
    if (v === undefined) delete process.env[k];
    else process.env[k] = v;
  };
  try {
    setEnv('OTTO_WAILS_SHELL', wailsShell ? '1' : undefined);
    setEnv('OTTO_STRICT_INSTALLED_UI', [...EDITION_STRICT_OMISSION_SLUGS].join(','));
    setEnv('VITE_OTTO_STRICT_THREADS_PLUGIN', '1');
    for (const [slug, mpath] of Object.entries(manifests)) {
      setEnv(`OTTO_INSTALLED_${slug.toUpperCase().replaceAll('-', '_')}_UI_ABI_MANIFEST`, mpath);
    }
    return fn();
  } finally {
    for (const [k, v] of Object.entries(saved)) {
      if (v === undefined) delete process.env[k]; else process.env[k] = v;
    }
  }
}

async function importGeneratedFacade(code, replacements) {
  let rewritten = code;
  for (const [spec, url] of Object.entries(replacements)) {
    rewritten = rewritten.replaceAll(JSON.stringify(spec), JSON.stringify(url));
  }
  const encoded = Buffer.from(rewritten, 'utf8').toString('base64');
  return import(`data:text/javascript;base64,${encoded}`);
}

function withMockWindow(mockWindow, fn) {
  const prevDescriptor = Object.getOwnPropertyDescriptor(globalThis, 'window');
  if (mockWindow === undefined) {
    delete globalThis.window;
  } else {
    Object.defineProperty(globalThis, 'window', {
      value: mockWindow,
      configurable: true,
      writable: true,
    });
  }
  const restore = () => {
    if (prevDescriptor) Object.defineProperty(globalThis, 'window', prevDescriptor);
    else delete globalThis.window;
  };
  try {
    const result = fn();
    if (result && typeof result.then === 'function') {
      return result.finally(restore);
    }
    restore();
    return result;
  } catch (err) {
    restore();
    throw err;
  }
}

function walkJsFiles(dir) {
  const out = [];
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const p = resolve(dir, ent.name);
    if (ent.isDirectory()) out.push(...walkJsFiles(p));
    else if (/\.(mjs|js|cjs)$/.test(ent.name)) out.push(p);
  }
  return out;
}

describe('desktop-438: Prebuilt ALL-21 plugin Wails @tauri-apps/api/* peer shim', () => {
  it('emits the Wails-aware @tauri-apps/api/core facade only under OTTO_WAILS_SHELL=1, keeps non-Wails builds 100% identical, preserves strict signatures & null hostInputs, and never spoofs __TAURI_INTERNALS__', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    assert.equal(Object.keys(manifests).length, 21);
    const coreFacadeId = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@tauri-apps/api/core');

    // Non-Wails build (OTTO_WAILS_SHELL unset): byte-identical raw re-export
    withStrictAll21Env(manifests, () => {
      const plugin = installedPluginAbi(UI_DIR);
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      let emitted = 0;
      plugin.buildStart.call({ error(msg) { throw new Error(msg); }, emitFile() { return `ref-${++emitted}`; } });
      assert.equal(
        plugin.load(coreFacadeId),
        'import "@tauri-apps/api/core"; export * from "@tauri-apps/api/core";',
      );
    }, { wailsShell: false });

    // Wails build (OTTO_WAILS_SHELL=1): Wails shim + preserveSignature:'strict' + hostInputs['@tauri-apps/api/core']===null
    withStrictAll21Env(manifests, () => {
      const plugin = installedPluginAbi(UI_DIR);
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      const emittedChunks = new Map();
      const emittedAssets = new Map();
      let emitted = 0;
      const ctx = {
        error(msg) { throw new Error(msg); },
        emitFile(file) {
          const ref = `ref-${++emitted}`;
          if (file.type === 'chunk') emittedChunks.set(file.id, { ...file, ref });
          if (file.type === 'asset') emittedAssets.set(file.fileName, file.source);
          return ref;
        },
        getFileName(ref) { return `assets/${ref}.js`; },
      };
      plugin.buildStart.call(ctx);

      const coreChunk = emittedChunks.get(coreFacadeId);
      assert.equal(coreChunk?.preserveSignature, 'strict');

      const coreCode = plugin.load(coreFacadeId);
      assert.equal(coreCode, tauriPeerFacadeSource('@tauri-apps/api/core'));
      assert.ok(coreCode.includes("window.location?.protocol === 'wails:'"));
      assert.ok(coreCode.includes('window.__OTTO_NATIVE__'));
      assert.ok(coreCode.includes('export async function invoke'));
      assert.ok(!coreCode.includes('__TAURI_INTERNALS__'), 'must never spoof or reference __TAURI_INTERNALS__');
      assert.ok(!coreCode.includes('wails-native'), 'must not import pre-barrier wails-native.ts');

      // Other peers remain untouched re-exports
      const yamlFacadeId = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('yaml');
      const yamlCode = plugin.load(yamlFacadeId);
      assert.equal(yamlCode, 'import "yaml"; export * from "yaml";');

      // Verify emitted ABI JSON preserves hostInputs['@tauri-apps/api/core'] === null
      plugin.generateBundle.handler.call(ctx, {}, {});
      const abiJson = JSON.parse(emittedAssets.get('assets/otto-installed-plugin-abi.json'));
      for (const slug of ['browser', 'ide', 'rooms']) {
        assert.equal(abiJson.plugins[slug].hostInputs['@tauri-apps/api/core'], null, `${slug} peer hostInput must stay null`);
      }
    }, { wailsShell: true });

    const abiSrc = readFileSync(resolve(UI_DIR, 'scripts/installed-plugin-abi.ts'), 'utf8');
    assert.ok(!abiSrc.includes('__TAURI_INTERNALS__'), 'installed-plugin-abi.ts must never spoof __TAURI_INTERNALS__');
    assert.ok(!abiSrc.includes('wails-native'), 'peer facade must not introduce any pre-barrier static import');
  });

  it('executes the generated @tauri-apps/api/core shim under simulated wails: + __OTTO_NATIVE__ for every prebuilt plugin command and enforces strict fallback outside Wails', async () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    let generatedCoreCode = '';
    withStrictAll21Env(manifests, () => {
      const plugin = installedPluginAbi(UI_DIR);
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      let emitted = 0;
      plugin.buildStart.call({ error(m) { throw new Error(m); }, emitFile() { return `ref-${++emitted}`; } });
      generatedCoreCode = plugin.load(INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@tauri-apps/api/core'));
    });

    const coreMod = await importGeneratedFacade(generatedCoreCode, {
      '@tauri-apps/api/core': TAURI_CORE_URL,
    });

    // All standard @tauri-apps/api/core named exports remain intact
    for (const exportName of [
      'Channel', 'PluginListener', 'Resource', 'SERIALIZE_TO_IPC_FN',
      'addPluginListener', 'checkPermissions', 'convertFileSrc',
      'invoke', 'isTauri', 'requestPermissions', 'transformCallback',
    ]) {
      assert.ok(exportName in coreMod, `missing @tauri-apps/api/core export: ${exportName}`);
    }

    // 1. Wails happy path for all prebuilt plugin commands (matching Go builtins.go / catalog.go / handlers.go)
    const calls = [];
    const hostRoomContext = {
      origin: 'https://room.example',
      credential: { room_id: 'room-abc', member_id: 'host-1', token: 'tok-xyz' },
    };
    const mockNative = {
      async invoke(command, args) {
        calls.push({ command, args });
        if (command === 'browser_clear_data') return null;
        if (command === 'get_host_room_context') return hostRoomContext;
        if (command === 'open_room_window') return 'room-1';
        if (command === 'open_host_room_window') return 'host-room-1';
        if (command === 'plugin:opener|open_path') throw new Error('unknown native command');
        throw new Error(`unexpected command: ${command}`);
      },
    };

    await withMockWindow({ location: { protocol: 'wails:' }, __OTTO_NATIVE__: mockNative }, async () => {
      // browser/chunks/BrowserView-N0UPkRxi.mjs:142 -> invoke("browser_clear_data")
      const cleared = await coreMod.invoke('browser_clear_data');
      assert.equal(cleared, null);

      // rooms/room-host.mjs:20 -> invoke("get_host_room_context")
      const ctx = await coreMod.invoke('get_host_room_context');
      assert.deepEqual(ctx, hostRoomContext);

      // rooms/chunks/RoomLobby-BfDQrhAr.mjs:218 -> invoke("open_room_window", { url })
      const inviteUrl = 'https://room.example/#/room/room-abc/invite1234567890';
      const roomLabel = await coreMod.invoke('open_room_window', { url: inviteUrl });
      assert.equal(roomLabel, 'room-1');

      // host room window helper parity -> invoke("open_host_room_window", { origin, credential })
      const hostLabel = await coreMod.invoke('open_host_room_window', hostRoomContext);
      assert.equal(hostLabel, 'host-room-1');

      // ide/chunks/IdeEditorSubbar-CbXZzh0U.mjs:373 -> invoke("plugin:opener|open_path", { path })
      // Must propagate Go Transport ErrUnknownCommand rejection cleanly so IDE's catch fallback runs.
      await assert.rejects(
        () => coreMod.invoke('plugin:opener|open_path', { path: '/tmp/example.ts' }),
        /unknown native command/,
      );
    });

    assert.deepEqual(calls, [
      { command: 'browser_clear_data', args: {} },
      { command: 'get_host_room_context', args: {} },
      { command: 'open_room_window', args: { url: 'https://room.example/#/room/room-abc/invite1234567890' } },
      { command: 'open_host_room_window', args: hostRoomContext },
      { command: 'plugin:opener|open_path', args: { path: '/tmp/example.ts' } },
    ]);

    // 2. Wails without attached __OTTO_NATIVE__ must reject cleanly (never fall back to raw Tauri)
    await withMockWindow({ location: { protocol: 'wails:' } }, async () => {
      await assert.rejects(
        () => coreMod.invoke('browser_clear_data'),
        /Wails native bridge unavailable/,
      );
    });

    // 3. Non-Wails (Tauri) must forward unchanged to raw @tauri-apps/api/core EVEN IF __OTTO_NATIVE__ is spoofed
    const tauriCalls = [];
    let spoofedNativeCalled = false;
    await withMockWindow({
      location: { protocol: 'tauri:' },
      __OTTO_NATIVE__: { invoke: async () => { spoofedNativeCalled = true; return 'spoofed'; } },
      __TAURI_INTERNALS__: {
        invoke: async (cmd, args, options) => {
          tauriCalls.push({ cmd, args, options });
          return 'from-tauri';
        },
      },
    }, async () => {
      const res = await coreMod.invoke('browser_clear_data', { scope: 'all' }, { headers: { 'x-test': '1' } });
      assert.equal(res, 'from-tauri');
    });
    assert.equal(spoofedNativeCalled, false, 'non-wails origin must never route to __OTTO_NATIVE__');
    assert.deepEqual(tauriCalls, [
      { cmd: 'browser_clear_data', args: { scope: 'all' }, options: { headers: { 'x-test': '1' } } },
    ]);

    // 4. Web (http:) without __TAURI_INTERNALS__ must ignore spoofed __OTTO_NATIVE__ and fail via raw Tauri
    await withMockWindow({
      location: { protocol: 'http:' },
      __OTTO_NATIVE__: { invoke: async () => { spoofedNativeCalled = true; return 'spoofed'; } },
    }, async () => {
      await assert.rejects(() => coreMod.invoke('browser_clear_data'));
    });
    assert.equal(spoofedNativeCalled, false);
  });

  it('executes the generated @tauri-apps/api/event shim wrapping raw __OTTO_NATIVE__ payloads as { event, id, payload } and falls back cleanly outside Wails', async () => {
    const eventCode = tauriPeerFacadeSource('@tauri-apps/api/event');
    assert.ok(eventCode, 'expected @tauri-apps/api/event facade source');
    const eventMod = await importGeneratedFacade(eventCode, {
      '@tauri-apps/api/event': TAURI_EVENT_URL,
    });

    for (const exportName of ['TauriEvent', 'emit', 'emitTo', 'listen', 'once']) {
      assert.ok(exportName in eventMod, `missing @tauri-apps/api/event export: ${exportName}`);
    }

    const listeners = new Map();
    const emitNative = (name, payload) => {
      for (const cb of [...(listeners.get(name) ?? [])]) cb(payload);
    };
    const mockNative = {
      listen(name, cb) {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name).add(cb);
        return () => {
          const set = listeners.get(name);
          if (set) {
            set.delete(cb);
            if (!set.size) listeners.delete(name);
          }
        };
      },
    };

    await withMockWindow({ location: { protocol: 'wails:' }, __OTTO_NATIVE__: mockNative }, async () => {
      const received = [];
      const unlisten = await eventMod.listen('otto://daemon-state', (ev) => received.push(ev));
      emitNative('otto://daemon-state', { running: true, pid: 42 });
      assert.deepEqual(received, [{ event: 'otto://daemon-state', id: 0, payload: { running: true, pid: 42 } }]);
      unlisten();
      emitNative('otto://daemon-state', { running: false, pid: 42 });
      assert.equal(received.length, 1, 'unlisten must stop future event deliveries');

      const onceReceived = [];
      await eventMod.once('otto://browser-url', (ev) => onceReceived.push(ev));
      emitNative('otto://browser-url', ['tab-1', 'https://example.com']);
      emitNative('otto://browser-url', ['tab-1', 'https://ignored.example']);
      assert.deepEqual(onceReceived, [{ event: 'otto://browser-url', id: 0, payload: ['tab-1', 'https://example.com'] }]);
      assert.equal(listeners.has('otto://browser-url'), false);
    });

    // Missing __OTTO_NATIVE__.listen under wails: must reject cleanly
    await withMockWindow({ location: { protocol: 'wails:' } }, async () => {
      await assert.rejects(
        () => eventMod.listen('otto://daemon-state', () => {}),
        /Wails native bridge unavailable/,
      );
    });

    // Non-Wails fallback routes through raw @tauri-apps/api/event (using __TAURI_INTERNALS__)
    const tauriInvokes = [];
    let nativeListenCalled = false;
    await withMockWindow({
      location: { protocol: 'tauri:' },
      __OTTO_NATIVE__: { listen: () => { nativeListenCalled = true; return () => {}; } },
      __TAURI_INTERNALS__: {
        transformCallback: () => 99,
        invoke: async (cmd, args) => {
          tauriInvokes.push({ cmd, args });
          return 7;
        },
      },
    }, async () => {
      const unlisten = await eventMod.listen('otto://daemon-state', () => {});
      assert.equal(typeof unlisten, 'function');
    });
    assert.equal(nativeListenCalled, false);
    assert.equal(tauriInvokes[0]?.cmd, 'plugin:event|listen');
    assert.equal(tauriInvokes[0]?.args?.event, 'otto://daemon-state');
  });

  it('causes ZERO source.hostInputs SHA-256 regressions across all 21 a328620e manifests (0 / 1,617) and verifies the exact prebuilt @tauri-apps/* call inventory', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    assert.equal(Object.keys(manifests).length, 21);

    let checkedHostInputs = 0;
    const mismatches = [];
    const discoveredTauriImports = [];
    const discoveredTauriInternals = [];

    for (const [slug, mpath] of Object.entries(manifests)) {
      const manifest = JSON.parse(readFileSync(mpath, 'utf8'));
      for (const [spec, expected] of Object.entries(manifest.source.hostInputs)) {
        if (!spec.startsWith('@otto/host/')) continue;
        checkedHostInputs += 1;
        const rel = spec.slice('@otto/host/'.length).replace(/\?url$/, '');
        const actual = sha256(realpathSync(resolve(SRC_DIR, rel)));
        if (actual !== expected) mismatches.push({ slug, spec, expected, actual });
      }

      const dir = dirname(mpath);
      for (const file of walkJsFiles(dir)) {
        const text = readFileSync(file, 'utf8');
        const rel = `${slug}/${relative(dir, file)}`;
        const imports = [...text.matchAll(/["'](@tauri-apps\/[^"']+)["']/g)].map((m) => m[1]);
        for (const imp of imports) discoveredTauriImports.push({ file: rel, specifier: imp });
        if (text.includes('__TAURI_INTERNALS__')) discoveredTauriInternals.push(rel);
      }
    }

    assert.equal(checkedHostInputs, 1617, `expected 1,617 hostInputs checked across 21 manifests, got ${checkedHostInputs}`);
    assert.deepEqual(mismatches, [], `ABI hostInputs regressions detected: ${JSON.stringify(mismatches)}`);

    assert.deepEqual(
      discoveredTauriImports.sort((a, b) => a.file.localeCompare(b.file)),
      [
        { file: 'browser/chunks/BrowserView-N0UPkRxi.mjs', specifier: '@tauri-apps/api/core' },
        { file: 'ide/chunks/IdeEditorSubbar-CbXZzh0U.mjs', specifier: '@tauri-apps/api/core' },
        { file: 'rooms/chunks/RoomLobby-BfDQrhAr.mjs', specifier: '@tauri-apps/api/core' },
        { file: 'rooms/room-host.mjs', specifier: '@tauri-apps/api/core' },
      ],
    );
    assert.deepEqual(discoveredTauriInternals, ['rooms/chunks/RoomLobby-BfDQrhAr.mjs']);
  });
});
