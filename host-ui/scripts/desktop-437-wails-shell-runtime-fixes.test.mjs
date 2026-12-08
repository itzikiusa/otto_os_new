import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import { compile } from 'svelte/compiler';
import {
  wailsClipboardSettingsGuard,
  wailsExternalOpen,
  wailsKeepAwakeGuard,
  wailsMenuBridge,
  wailsNativeBrowser,
  wailsNativeZoom,
  wailsNotificationsBridge,
  wailsPaletteKeepAwakeGuard,
  wailsSettingsSections,
  wailsShellEntry,
  wailsShellHtml,
  wailsSidePaneLeaveGuard,
  wailsSnipEditorBridge,
  wailsTrayHiddenListener,
  wailsUiIsTauri,
  wailsUpdatesSourceAdapter,
  wailsWindowDrag,
  wailsWindowRoute,
} from './wails-shell.ts';

const UI_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const MANIFESTS_MAP = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const EXPECTED_MANIFESTS_SHA = 'a328620e42feac31fb04d1f8ac6236d4f90ca718a3f9c90f936cda1a9a5cf4f9';
const GO_BRIDGE_DIR = '/private/tmp/otto-go-retest-release-profile.dlosd9v9/go-src/internal/desktop/bridge';
const EXPECTED_BUDGET_SHA_PREFIX = 'e10c5ea7';

const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');
const readUi = (rel) => readFileSync(join(UI_ROOT, rel), 'utf8');

/**
 * Strip TypeScript types from a transformed module and execute it in a clean
 * VM context with explicit `window`, `location`, and stubbed imports.
 * Static `import` statements are replaced by bindings pulled from `deps`;
 * `export` keywords are collected onto `exports`.
 */
function evalTransformedModule(tsSource, { windowObj, deps = {}, extraGlobals = {} }) {
  const stripped = stripTypeScriptTypes(tsSource, { mode: 'strip' });
  const lines = stripped.split('\n');
  const exportNames = [];
  const rewritten = [];

  for (let i = 0; i < lines.length; i += 1) {
    let line = lines[i];
    if (/^\s*import\s+/.test(line)) {
      // Accumulate multi-line import statement until trailing semicolon or `from '...'`
      let stmt = line;
      while (!/;\s*$/.test(stmt) && i + 1 < lines.length) {
        i += 1;
        stmt += '\n' + lines[i];
      }
      const m = stmt.match(/import\s+([\s\S]+?)\s+from\s+['"]([^'"]+)['"]\s*;?/);
      if (m) {
        const spec = m[1].trim();
        const mod = m[2];
        if (spec.startsWith('{')) {
          const inner = spec.slice(1, -1).replace(/\s+as\s+/g, ': ');
          rewritten.push(`const { ${inner} } = __deps[${JSON.stringify(mod)}];`);
        } else {
          rewritten.push(`const ${spec} = __deps[${JSON.stringify(mod)}].default ?? __deps[${JSON.stringify(mod)}];`);
        }
      }
      continue;
    }

    const expFn = line.match(/^export\s+(async\s+)?function\s+([A-Za-z0-9_$]+)/);
    if (expFn) {
      exportNames.push(expFn[2]);
      line = line.replace(/^export\s+/, '');
    } else {
      const expConst = line.match(/^export\s+(?:const|let|var|class)\s+([A-Za-z0-9_$]+)/);
      if (expConst) {
        exportNames.push(expConst[1]);
        line = line.replace(/^export\s+/, '');
      }
    }
    rewritten.push(line);
  }

  const body =
    rewritten.join('\n') +
    '\n' +
    exportNames.map((n) => `__exports[${JSON.stringify(n)}] = ${n};`).join('\n');

  const exportsObj = {};
  const ctx = vm.createContext({
    window: windowObj,
    location: windowObj?.location,
    console,
    setTimeout,
    clearTimeout,
    queueMicrotask,
    URL,
    URLSearchParams,
    __deps: deps,
    __exports: exportsObj,
    ...extraGlobals,
  });
  vm.runInContext(body, ctx);
  return exportsObj;
}

/** Create a mock `window.__OTTO_NATIVE__` matching Go `bootstrap.js:55-58` (raw payload delivery). */
function createMockNativeBridge(invokeImpl) {
  const invokes = [];
  const listeners = new Map();
  const unlistenCalls = [];
  const bridge = {
    async invoke(command, args) {
      invokes.push({ command, args: JSON.parse(JSON.stringify(args ?? {})) });
      if (invokeImpl) return invokeImpl(command, args);
      return null;
    },
    listen(name, cb) {
      if (!listeners.has(name)) listeners.set(name, new Set());
      listeners.get(name).add(cb);
      return () => {
        unlistenCalls.push(name);
        listeners.get(name)?.delete(cb);
      };
    },
  };
  const emit = (name, payload) => {
    for (const cb of [...(listeners.get(name) ?? [])]) cb(payload);
  };
  return { bridge, invokes, listeners, unlistenCalls, emit };
}

describe('desktop-437: Wails shell bridge & settings runtime fixes', () => {
  it('matches every anchor in wailsShellEntry() against real on-disk ui/src files and compiles all transformed Svelte components', () => {
    const plugin = wailsShellEntry();
    plugin.configResolved({ root: UI_ROOT });

    const targets = [
      'src/lib/api/client.ts',
      'src/lib/win.ts',
      'src/lib/router.svelte.ts',
      'src/lib/sidebar.ts',
      'src/shell/pages.svelte.ts',
      'src/main.ts',
      'src/modules/browser/clearBrowsingData.ts',
      'src/lib/stores/ui.svelte.ts',
      'src/modules/settings/sections.ts',
      'src/shell/paletteSources.svelte.ts',
      'src/lib/keepAwake.svelte.ts',
      'src/lib/windowDrag.ts',
      'src/lib/menu.ts',
      'src/lib/stores/notifications.svelte.ts',
      'src/modules/snip/SnipEditor.svelte',
      'src/lib/external.ts',
      'src/modules/desktop/TrayPage.svelte',
      'src/lib/stores/sidePane.svelte.ts',
      'src/modules/settings/KeepAwakeSettings.svelte',
      'src/modules/settings/ClipboardSettings.svelte',
      'src/lib/stores/updates.svelte.ts',
      'src/shell/Navigator.svelte',
      'src/shell/Rail.svelte',
      'src/lib/nativeBrowser.ts',
      'src/modules/settings/daemonRestart.ts',
      'src/modules/desktop/daemonState.ts',
      'src/lib/dockBadge.ts',
      'src/lib/trayStatus.ts',
      'src/lib/snip.ts',
      'src/modules/settings/SnipSettings.svelte',
      'src/lib/desktop.ts',
      'src/lib/nativePane.ts',
      'src/modules/rooms/room-window.ts',
      'src/modules/rooms/RoomHost.svelte',
      'src/modules/rooms/RoomLobby.svelte',
    ];

    for (const rel of targets) {
      const fullPath = resolve(UI_ROOT, rel);
      const original = readFileSync(fullPath, 'utf8');
      const transformed = plugin.transform(original, fullPath);
      assert.equal(typeof transformed, 'string', `transform must return code for ${rel}`);
      assert.notEqual(transformed, original, `transform must modify ${rel}`);

      if (rel.endsWith('.svelte')) {
        const res = compile(transformed, { filename: fullPath, generate: 'client' });
        assert.ok(res.js?.code?.length > 0, `transformed ${rel} must compile under Svelte 5`);
      }
    }

    const html = readFileSync(resolve(UI_ROOT, 'index.html'), 'utf8');
    const transformedHtml = wailsShellHtml(html);
    assert.ok(transformedHtml.includes('/src/wailsMain.ts'));
  });

  it('Bug 1 (BLOCKING): webview_set_zoom sends { scale } matching Go builtins.go ZoomArgs.Scale (never { factor })', async () => {
    const builtinsGo = readFileSync(join(GO_BRIDGE_DIR, 'builtins.go'), 'utf8');
    assert.ok(builtinsGo.includes('Name: "webview_set_zoom"'));
    assert.ok(builtinsGo.includes('required: []string{"scale"}'));
    assert.ok(builtinsGo.includes('Scale float64 `json:"scale"`'));

    const uiSrc = readUi('src/lib/stores/ui.svelte.ts');
    const transformed = wailsNativeZoom(wailsUiIsTauri(uiSrc));
    assert.equal(transformed.includes('factor: this.zoom'), false, 'must not send { factor }');
    assert.ok(transformed.includes("invoke('webview_set_zoom', { scale: this.zoom })"));

    // Extract and run applyNativeZoom directly against mock __OTTO_NATIVE__
    const methodMatch = transformed.match(/async applyNativeZoom\(\): Promise<void> \{[\s\S]*?\n  \}/);
    assert.ok(methodMatch, 'applyNativeZoom method extracted');
    const methodJs = stripTypeScriptTypes(`class T { zoom = 1.25; ${methodMatch[0]} }`, { mode: 'strip' });

    const { bridge, invokes } = createMockNativeBridge();
    const wailsWin = { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge };
    const T = vm.runInNewContext(`${methodJs}; T;`, { window: wailsWin, isTauri: true });
    await new T().applyNativeZoom();
    assert.deepEqual(invokes, [{ command: 'webview_set_zoom', args: { scale: 1.25 } }]);

    // Non-Wails web: no-op
    const webWin = { location: { protocol: 'http:' } };
    const TWeb = vm.runInNewContext(`${methodJs}; T;`, { window: webWin, isTauri: false });
    await new TWeb().applyNativeZoom();
  });

  it('Bug 2 (BLOCKING): wailsNativeBrowser unwraps raw bootstrap.js payloads for otto://browser-new-tab and otto://browser-url', async () => {
    const eventsGo = readFileSync(join(GO_BRIDGE_DIR, 'events.go'), 'utf8');
    assert.ok(eventsGo.includes('"otto://browser-url", [2]string{id, url}'));
    assert.ok(eventsGo.includes('"otto://browser-new-tab", url'));

    const transformed = wailsNativeBrowser(readUi('src/lib/nativeBrowser.ts'));
    const { bridge, invokes, emit } = createMockNativeBridge();
    const wailsWin = { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge };

    const mod = evalTransformedModule(transformed, {
      windowObj: wailsWin,
      deps: { './desktop': { isTauri: true, isEmbedded: false } },
    });
    assert.equal(mod.nativeBrowserAvailable, true);

    await mod.nativeBrowser.open('tab-1', 'https://otto.test', { x: 0, y: 0, width: 800, height: 600 });
    assert.deepEqual(invokes[0], {
      command: 'browser_open',
      args: { id: 'tab-1', url: 'https://otto.test', x: 0, y: 0, width: 800, height: 600 },
    });

    const newTabs = [];
    const offNewTab = await mod.nativeBrowser.onNewTab((url) => newTabs.push(url));
    // Raw string (actual Go bootstrap.js payload)
    emit('otto://browser-new-tab', 'https://otto.test/raw');
    // Wrapped fallback
    emit('otto://browser-new-tab', { payload: 'https://otto.test/wrapped' });
    // Malformed payloads must be safely ignored without throwing
    emit('otto://browser-new-tab', null);
    emit('otto://browser-new-tab', { bad: true });
    offNewTab();
    assert.deepEqual(newTabs, ['https://otto.test/raw', 'https://otto.test/wrapped']);

    const urlEvents = [];
    const offUrl = await mod.nativeBrowser.onUrlChange((id, url) => urlEvents.push([id, url]));
    // Raw [id, url] tuple (actual Go bootstrap.js payload)
    emit('otto://browser-url', ['tab-1', 'https://otto.test/navigated']);
    // Wrapped fallback
    emit('otto://browser-url', { payload: ['tab-2', 'https://otto.test/wrapped-url'] });
    // Malformed payloads must not throw TypeError
    emit('otto://browser-url', null);
    emit('otto://browser-url', ['only-one']);
    offUrl();
    assert.deepEqual(urlEvents, [
      ['tab-1', 'https://otto.test/navigated'],
      ['tab-2', 'https://otto.test/wrapped-url'],
    ]);

    // Non-Wails web: nativeBrowserAvailable = false, listeners return no-op
    const webMod = evalTransformedModule(transformed, {
      windowObj: { location: { protocol: 'http:' } },
      deps: { './desktop': { isTauri: false, isEmbedded: false } },
    });
    assert.equal(webMod.nativeBrowserAvailable, false);
    assert.equal(await webMod.nativeBrowser.open('t', 'https://x', { x: 0, y: 0, width: 1, height: 1 }), undefined);
  });

  it('Bug 3 (HIGH): ClipboardSettings.svelte never hangs on <Skeleton> in Wails and skips load()', () => {
    const transformed = wailsClipboardSettingsGuard(readUi('src/modules/settings/ClipboardSettings.svelte'));
    assert.ok(transformed.includes("if (isTauri && (typeof window === 'undefined' || window.location.protocol !== 'wails:')) void load();"));
    assert.ok(transformed.includes("{#if !isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')}"));
    assert.ok(transformed.includes('Clipboard history is not yet available in this desktop shell.'));

    // Verify Svelte 5 compiles cleanly and check SSR/branch evaluation logic
    const compiled = compile(transformed, { filename: 'ClipboardSettings.svelte', generate: 'server' });
    assert.ok(compiled.js.code.includes('Clipboard history is not yet available in this desktop shell.'));

    // Evaluate both conditions directly under wails:, http:, and non-Wails Tauri
    const evalBranch = (win, isTauri) =>
      ({
        ...vm.runInNewContext(
          `({
            callsLoad: Boolean(isTauri && (typeof window === 'undefined' || window.location.protocol !== 'wails:')),
            hitsFallbackNotice: Boolean(!isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')),
            noticeText: typeof window !== 'undefined' && window.location.protocol === 'wails:'
              ? 'Clipboard history is not yet available in this desktop shell.'
              : 'Clipboard history is available in the Otto desktop app.',
          })`,
          { window: win, isTauri },
        ),
      });

    // Wails: isTauri is true (from wailsDesktopBridge), load suppressed, hits notice (never <Skeleton>!)
    assert.deepEqual(evalBranch({ location: { protocol: 'wails:' } }, true), {
      callsLoad: false,
      hitsFallbackNotice: true,
      noticeText: 'Clipboard history is not yet available in this desktop shell.',
    });
    // Non-Wails Tauri: load runs, does NOT hit fallback notice
    assert.deepEqual(evalBranch({ location: { protocol: 'tauri:' } }, true), {
      callsLoad: true,
      hitsFallbackNotice: false,
      noticeText: 'Clipboard history is available in the Otto desktop app.',
    });
    // Plain web: load does not run, hits standard desktop-app notice
    assert.deepEqual(evalBranch({ location: { protocol: 'http:' } }, false), {
      callsLoad: false,
      hitsFallbackNotice: true,
      noticeText: 'Clipboard history is available in the Otto desktop app.',
    });
  });

  it('Bug 4 (HIGH): settings/sections.ts inDesktopApp() and ui.svelte.ts isTauri return true under owned Wails, false under web/unowned, and keepAwake/updates consumers stay safe', () => {
    const sectionsTs = wailsSettingsSections(readUi('src/modules/settings/sections.ts'));
    const { bridge } = createMockNativeBridge();
    const rootAccess = { isRoot: true, can: () => true };

    const sectionsWails = evalTransformedModule(sectionsTs, {
      windowObj: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge },
    });
    assert.equal(sectionsWails.canOpenSection(sectionsWails.findSection('updates'), rootAccess), true);

    const sectionsWeb = evalTransformedModule(sectionsTs, {
      windowObj: { location: { protocol: 'http:' } },
    });
    assert.equal(sectionsWeb.canOpenSection(sectionsWeb.findSection('updates'), rootAccess), false);

    // Spoofed wails: without __OTTO_NATIVE__.invoke must stay false (never weaken guard)
    const sectionsUnowned = evalTransformedModule(sectionsTs, {
      windowObj: { location: { protocol: 'wails:' } },
    });
    assert.equal(sectionsUnowned.canOpenSection(sectionsUnowned.findSection('updates'), rootAccess), false);

    // ui.svelte.ts exported isTauri expression
    const uiTs = wailsNativeZoom(wailsUiIsTauri(readUi('src/lib/stores/ui.svelte.ts')));
    const isTauriMatch = uiTs.match(/const hasOwnedWailsNative =[\s\S]*?export const isTauri =[\s\S]*?;/);
    assert.ok(isTauriMatch, 'extracted isTauri declaration from ui.svelte.ts');
    const exprJs = stripTypeScriptTypes(isTauriMatch[0].replace(/^export /m, ''), { mode: 'strip' });

    const evalUiIsTauri = (win) => vm.runInNewContext(`${exprJs}; isTauri;`, { window: win });
    assert.equal(evalUiIsTauri({ location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge }), true);
    assert.equal(evalUiIsTauri({ location: { protocol: 'http:' } }), false);
    assert.equal(evalUiIsTauri({ location: { protocol: 'wails:' } }), false);
    assert.equal(evalUiIsTauri({ location: { protocol: 'http:' }, __TAURI_INTERNALS__: {} }), true);

    // Consumer safety audit: paletteSources keepAwake block & keepAwake store are guarded under wails:
    const paletteTs = wailsPaletteKeepAwakeGuard(readUi('src/shell/paletteSources.svelte.ts'));
    assert.ok(paletteTs.includes("if (!isTauri || (typeof window !== 'undefined' && window.location.protocol === 'wails:')) return;"));

    const keepAwakeTs = wailsKeepAwakeGuard(readUi('src/lib/keepAwake.svelte.ts'));
    assert.ok(keepAwakeTs.includes('if (!isTauri || inWailsHost() || this.#started) return;'));
    assert.ok(keepAwakeTs.includes("if (inWailsHost()) throw new Error('Keep awake is not available in this desktop shell.');"));

    // updates.svelte.ts stays safe under wails: (source channel adapter, zero Tauri IPC)
    const updatesTs = wailsUpdatesSourceAdapter(readUi('src/lib/stores/updates.svelte.ts'));
    assert.ok(updatesTs.includes("const WAILS_SOURCE_UPDATE_STATE: UpdateState = { phase: 'idle', channel: 'source', current: 'wails' };"));
  });

  it('Bug 5A (MEDIUM): windowDrag.ts bridges window_start_dragging and window_toggle_maximize', async () => {
    const transformed = wailsWindowDrag(readUi('src/lib/windowDrag.ts'));
    const { bridge, invokes } = createMockNativeBridge();

    const mod = evalTransformedModule(transformed, {
      windowObj: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge },
      deps: { './desktop': { isNativePane: false } },
    });

    // Single click -> window_start_dragging
    await mod.startWindowDrag({ button: 0, detail: 1, target: { closest: () => null } });
    // Double click -> window_toggle_maximize
    await mod.startWindowDrag({ button: 0, detail: 2, target: { closest: () => null } });
    // Interactive control click -> ignored
    await mod.startWindowDrag({ button: 0, detail: 1, target: { closest: () => ({}) } });
    // Non-primary mouse button -> ignored
    await mod.startWindowDrag({ button: 2, detail: 1, target: { closest: () => null } });

    assert.deepEqual(invokes, [
      { command: 'window_start_dragging', args: {} },
      { command: 'window_toggle_maximize', args: {} },
    ]);

    // Non-Wails web: no-op
    const webMod = evalTransformedModule(transformed, {
      windowObj: { location: { protocol: 'http:' } },
      deps: { './desktop': { isNativePane: false } },
    });
    await webMod.startWindowDrag({ button: 0, detail: 1, target: { closest: () => null } });
  });

  it('Bug 5B (MEDIUM): menu.ts bridges attachMenuBridge via __OTTO_NATIVE__.listen("otto://menu") with raw string payloads', async () => {
    const transformed = wailsMenuBridge(readUi('src/lib/menu.ts'));
    const { bridge, unlistenCalls, emit } = createMockNativeBridge();

    let zoomInCount = 0;
    let routeTarget = null;
    let unguardCount = 0;
    const stubDeps = {
      './stores/ui.svelte': { ui: { modalCount: 0, zoomIn: () => { zoomInCount += 1; } } },
      './stores/workspace.svelte': { ws: { closeActiveTab: () => false } },
      './router.svelte': { router: { go: (r) => { routeTarget = r; } } },
      './snip': { startSnip: () => {} },
      './keepAwake.svelte': { keepAwake: { promptCustom: () => {} } },
      './selectall': { selectAllInFocus: () => {} },
      './undoredo': { installUndoKeyGuard: () => () => { unguardCount += 1; }, undoRedoInFocus: () => {} },
      './stores/sidePane.svelte': { sidePane: { handleMenu: () => false, nativeState: null, focused: false } },
      './nativePane': { nativePane: { focus: () => Promise.resolve() } },
      './desktop': { isEmbedded: false, closePopoutWindow: () => Promise.resolve(false) },
      './embedGuest': { postToHost: () => {} },
      './keys': { dismissTopDialog: () => {}, keyContext: { terminalFocused: false }, modalKeyVerdict: () => 'allow', pageClaimsAlias: () => false },
      './stores/sessionScope': { sessionVerbsApply: () => true },
      './stores/updates.svelte': { updates: { openDialog: () => {}, restartNow: () => Promise.resolve() } },
    };

    const mod = evalTransformedModule(transformed, {
      windowObj: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge },
      deps: stubDeps,
    });

    const stop = await mod.attachMenuBridge();
    // Raw string from Go events.go:165,169,183 + bootstrap.js:57
    emit('otto://menu', 'zoom-in');
    // Wrapped fallback
    emit('otto://menu', { payload: 'settings' });
    assert.equal(zoomInCount, 1);
    assert.equal(routeTarget, 'settings/appearance');

    stop();
    assert.equal(unguardCount, 1);
    assert.deepEqual(unlistenCalls, ['otto://menu']);

    // Non-Wails web: no-op
    const webMod = evalTransformedModule(transformed, {
      windowObj: { location: { protocol: 'http:' } },
      deps: stubDeps,
    });
    const webStop = await webMod.attachMenuBridge();
    webStop();
    assert.equal(unguardCount, 1);
  });

  it('Bug 5C (MEDIUM): notifications.svelte.ts bridges plugin:notification|* builtins with exact Go NotifyArgs shape', async () => {
    const transformed = wailsNotificationsBridge(readUi('src/lib/stores/notifications.svelte.ts'));
    assert.ok(transformed.includes('hasOwnedWailsNative'));

    // Extract isTauri + fireNative body to run directly against mock __OTTO_NATIVE__
    const headerMatch = transformed.match(/const hasOwnedWailsNative =[\s\S]*?const isTauri =[\s\S]*?;/);
    const fnMatch = transformed.match(/private async fireNative\(notice: Notice\): Promise<void> \{[\s\S]*?\n  \}/);
    assert.ok(headerMatch && fnMatch);
    const js = stripTypeScriptTypes(
      `${headerMatch[0]}\nclass N { permissionRequested = false; ${fnMatch[0].replace(/^private /, '')} }`,
      { mode: 'strip' },
    );

    // Case 1: permission null -> requests permission -> granted -> sends notify with { options: { title, body } }
    const m1 = createMockNativeBridge((cmd) => {
      if (cmd === 'plugin:notification|is_permission_granted') return null;
      if (cmd === 'plugin:notification|request_permission') return 'granted';
      return null;
    });
    const N1 = vm.runInNewContext(`${js}; N;`, {
      window: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: m1.bridge },
      isEmbedded: false,
    });
    await new N1().fireNative({ title: 'Agent waiting', body: 'Needs approval' });
    assert.deepEqual(m1.invokes, [
      { command: 'plugin:notification|is_permission_granted', args: {} },
      { command: 'plugin:notification|request_permission', args: {} },
      { command: 'plugin:notification|notify', args: { options: { title: 'Agent waiting', body: 'Needs approval' } } },
    ]);

    // Case 2: permission already true -> skips request_permission
    const m2 = createMockNativeBridge((cmd) => (cmd === 'plugin:notification|is_permission_granted' ? true : null));
    const N2 = vm.runInNewContext(`${js}; N;`, {
      window: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: m2.bridge },
      isEmbedded: false,
    });
    await new N2().fireNative({ title: 'Done', body: 'All clear' });
    assert.deepEqual(m2.invokes, [
      { command: 'plugin:notification|is_permission_granted', args: {} },
      { command: 'plugin:notification|notify', args: { options: { title: 'Done', body: 'All clear' } } },
    ]);

    // Case 3: non-Wails web -> no-op
    const NWeb = vm.runInNewContext(`${js}; N;`, {
      window: { location: { protocol: 'http:' } },
      isEmbedded: false,
    });
    await new NWeb().fireNative({ title: 'Ignored', body: '' });
  });

  it('Bug 5D (MEDIUM): SnipEditor.svelte bridges window_close_guard, otto://window-close-requested, window_close_decide, and window_close', async () => {
    const transformed = wailsSnipEditorBridge(readUi('src/modules/snip/SnipEditor.svelte'));
    const compiled = compile(transformed, { filename: 'SnipEditor.svelte', generate: 'client' });
    assert.ok(compiled.js.code.length > 0);

    // Extract the close-guard onMount body and close() function from transformed Svelte script
    const mountMatch = transformed.match(/onMount\(\(\) => \{\n    if \(!isTauri\) return;[\s\S]*?\n  \}\);/);
    const closeMatch = transformed.match(/async function close\(\): Promise<void> \{[\s\S]*?\n  \}/);
    assert.ok(mountMatch && closeMatch);

    const { bridge, invokes, unlistenCalls, emit } = createMockNativeBridge();
    let mountCleanup;
    let approveResult = false;
    const harnessJs = stripTypeScriptTypes(
      `let allowClose = false;
       const isTauri = true;
       const isSecondaryWindow = true;
       const approveLeave = async () => __getApprove();
       const toastError = () => {};
       const toasts = { warn: () => {} };
       const loadErrorText = (e) => String(e);
       const router = { canGoBack: false, back: () => {}, go: () => {} };
       const onMount = (fn) => { __setCleanup(fn()); };
       ${mountMatch[0]}
       ${closeMatch[0]}
       ({ close, getAllowClose: () => allowClose });`,
      { mode: 'strip' },
    );

    const api = vm.runInNewContext(harnessJs, {
      window: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge },
      __getApprove: () => approveResult,
      __setCleanup: (fn) => { mountCleanup = fn; },
    });

    // Mount installed guard { enabled: true }
    assert.deepEqual(invokes[0], { command: 'window_close_guard', args: { enabled: true } });

    // Close requested when user rejects leave -> window_close_decide { requestId, allow: false }
    approveResult = false;
    emit('otto://window-close-requested', { requestId: 'req-deny' });
    await new Promise((r) => setTimeout(r, 10));
    assert.deepEqual(invokes[1], { command: 'window_close_decide', args: { requestId: 'req-deny', allow: false } });
    assert.equal(api.getAllowClose(), false);

    // Close requested when user approves leave -> window_close_decide { requestId, allow: true }
    approveResult = true;
    emit('otto://window-close-requested', { requestId: 'req-allow' });
    await new Promise((r) => setTimeout(r, 10));
    assert.deepEqual(invokes[2], { command: 'window_close_decide', args: { requestId: 'req-allow', allow: true } });
    assert.equal(api.getAllowClose(), true);

    // Explicit close() invokes window_close {}
    await api.close();
    assert.deepEqual(invokes[3], { command: 'window_close', args: {} });

    // Cleanup unlistens and disables guard { enabled: false }
    mountCleanup();
    assert.deepEqual(unlistenCalls, ['otto://window-close-requested']);
    assert.deepEqual(invokes[4], { command: 'window_close_guard', args: { enabled: false } });
  });

  it('Bug 5E (MEDIUM): external.ts routes Wails external URLs to authorized plugin:shell|open (not denied plugin:opener|open_url), TrayPage uses native listen, and router/sidePane skip unbridged emitTo', async () => {
    // external.ts
    const extTransformed = wailsExternalOpen(readUi('src/lib/external.ts'));
    const { bridge, invokes } = createMockNativeBridge();
    let webOpened = null;
    const stubDeps = {
      './desktop': { isEmbedded: false },
      './embedGuest': { postToHost: () => {} },
      './toastError': { toastError: () => {} },
    };

    const extWails = evalTransformedModule(extTransformed, {
      windowObj: { location: { protocol: 'wails:' }, __OTTO_NATIVE__: bridge, open: (...a) => { webOpened = a; } },
      deps: stubDeps,
    });
    await extWails.openExternal('HTTPS://example.com/docs');
    await extWails.openExternal('MAILTO:hi@example.com');
    await extWails.openExternal('javascript:alert(1)');
    assert.deepEqual(invokes, [
      { command: 'plugin:shell|open', args: { path: 'https://example.com/docs' } },
      { command: 'plugin:shell|open', args: { path: 'mailto:hi@example.com' } },
    ]);
    assert.equal(webOpened, null);

    // Non-Wails web still uses window.open
    const extWeb = evalTransformedModule(extTransformed, {
      windowObj: { location: { protocol: 'http:' }, open: (...a) => { webOpened = a; } },
      deps: stubDeps,
    });
    await extWeb.openExternal('https://example.com/web');
    assert.deepEqual(JSON.parse(JSON.stringify(webOpened)), ['https://example.com/web', '_blank', 'noopener,noreferrer']);

    // TrayPage.svelte listens to otto://tray-hidden via __OTTO_NATIVE__.listen under wails:
    const trayTransformed = wailsTrayHiddenListener(readUi('src/modules/desktop/TrayPage.svelte'));
    assert.ok(trayTransformed.includes("listen('otto://tray-hidden', onHidden)"));
    assert.ok(compile(trayTransformed, { filename: 'TrayPage.svelte', generate: 'client' }).js.code.length > 0);

    // router.svelte.ts & sidePane.svelte.ts skip unbridged Tauri emitTo under wails:
    const routerTransformed = wailsWindowRoute(readUi('src/lib/router.svelte.ts'));
    assert.ok(routerTransformed.includes('if (!IS_WAILS && isNativePane && nativePaneContext) {'));

    const sidePaneTransformed = wailsSidePaneLeaveGuard(readUi('src/lib/stores/sidePane.svelte.ts'));
    assert.ok(sidePaneTransformed.includes("if (typeof window !== 'undefined' && window.location.protocol === 'wails:') return true;"));
  });

  it('Invariants: 0/1,617 source.hostInputs ABI regressions across all 21 manifests (a328620e) and bundle-budget.json (e10c5ea7) unchanged', () => {
    assert.equal(sha256(MANIFESTS_MAP), EXPECTED_MANIFESTS_SHA);
    assert.ok(sha256(join(UI_ROOT, 'scripts/bundle-budget.json')).startsWith(EXPECTED_BUDGET_SHA_PREFIX));

    const map = JSON.parse(readFileSync(MANIFESTS_MAP, 'utf8'));
    const slugs = Object.keys(map).sort();
    assert.equal(slugs.length, 21);

    let checked = 0;
    const mismatches = [];
    for (const slug of slugs) {
      const manifestPath = typeof map[slug] === 'string' ? map[slug] : map[slug].path;
      const doc = JSON.parse(readFileSync(manifestPath, 'utf8'));
      for (const [spec, expectedHash] of Object.entries(doc.source?.hostInputs ?? {})) {
        if (!spec.startsWith('@otto/host/')) continue;
        checked += 1;
        const localFile = join(UI_ROOT, 'src', spec.slice('@otto/host/'.length).split('?')[0]);
        assert.ok(existsSync(localFile), `missing hostInput ${spec}`);
        if (sha256(localFile) !== expectedHash) mismatches.push({ slug, spec });
      }
    }
    // Ensure zero new static cross-module imports are introduced by any desktop-437 transform (cycle safety)
    const countImports = (src) => (src.match(/^\s*import\s+/gm) ?? []).length;
    for (const [rel, fn] of [
      ['src/lib/stores/ui.svelte.ts', (s) => wailsNativeZoom(wailsUiIsTauri(s))],
      ['src/modules/settings/sections.ts', wailsSettingsSections],
      ['src/shell/paletteSources.svelte.ts', wailsPaletteKeepAwakeGuard],
      ['src/lib/keepAwake.svelte.ts', wailsKeepAwakeGuard],
      ['src/lib/windowDrag.ts', wailsWindowDrag],
      ['src/lib/menu.ts', wailsMenuBridge],
      ['src/lib/stores/notifications.svelte.ts', wailsNotificationsBridge],
      ['src/modules/snip/SnipEditor.svelte', wailsSnipEditorBridge],
      ['src/lib/external.ts', wailsExternalOpen],
      ['src/modules/desktop/TrayPage.svelte', wailsTrayHiddenListener],
      ['src/lib/stores/sidePane.svelte.ts', wailsSidePaneLeaveGuard],
      ['src/modules/settings/ClipboardSettings.svelte', wailsClipboardSettingsGuard],
      ['src/lib/nativeBrowser.ts', wailsNativeBrowser],
    ]) {
      const orig = readUi(rel);
      assert.equal(countImports(fn(orig)), countImports(orig), `${rel} transform must not add static imports`);
    }

    assert.equal(checked, 1617);
    assert.deepEqual(mismatches, []);
  });
});
