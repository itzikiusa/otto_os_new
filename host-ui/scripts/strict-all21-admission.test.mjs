import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { EDITION_STRICT_OMISSION_SLUGS, resolveEditionRoute } from '../src/lib/editionRouteResolution.ts';
import { INSTALLED_PLUGIN_UI_ROUTES } from '../src/lib/installedPluginUiRoutes.ts';
import { INSTALLED_PLUGIN_ABI_FACADE_ID, installedPluginAbi } from './installed-plugin-abi.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');
const MANIFEST_MAP_PATH = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');
const facadeKey = (specifier) => createHash('sha256').update(specifier).digest('hex').slice(0, 16);

const ALL_20_STRICT_SLUGS = [...EDITION_STRICT_OMISSION_SLUGS];

function withStrictEnv(strictSlugs, manifests, fn) {
  const saved = {};
  const setEnv = (k, v) => { saved[k] = process.env[k]; process.env[k] = v; };
  try {
    setEnv('OTTO_STRICT_INSTALLED_UI', strictSlugs.join(','));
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

describe('desktop-428: ALL 21/21 installed-only admission incl. Agents terminal mode, embedded API, Containers, Kubernetes, and Rooms', () => {
  it('covers all 20 OTTO_STRICT_INSTALLED_UI packages (+ threads = 21/21) with explicit edition-disabled routes for Agents/Containers/K8s/Rooms', () => {
    const allRouteSlugs = Object.keys(INSTALLED_PLUGIN_UI_ROUTES).filter((s) => s !== 'threads').sort();
    assert.deepEqual([...EDITION_STRICT_OMISSION_SLUGS].sort(), allRouteSlugs);
    assert.equal(EDITION_STRICT_OMISSION_SLUGS.length, 20);

    const basic = { compatibility_fallback: false, choices: {} };
    for (const [route, slug] of [
      ['agents', 'agents'], ['s', 'agents'], ['containers', 'containers'],
      ['kubernetes', 'kubernetes'], ['rooms', 'rooms'], ['room', 'rooms'], ['room-host', 'rooms'],
    ]) {
      const dec = resolveEditionRoute(basic, route);
      assert.equal(dec.state, 'disabled', `${route} must be disabled in Basic`);
      assert.equal(dec.slug, slug);
      assert.equal(dec.recoveryRoute, `settings/plugins/otto/${slug}`);
    }

    const appRoot = readFileSync(resolve(SRC_DIR, 'App.svelte'), 'utf8');
    assert.ok(appRoot.includes("if (auth.phase === 'ready' && resolveEditionRoute(profile, route).state === 'disabled')"));
    assert.ok(appRoot.includes("throw new InstalledPluginUiRequiredError('rooms');"));
    assert.ok(appRoot.includes("if (auth.phase === 'ready' && resolveEditionRoute(profile, 's').state === 'disabled')"));
    assert.ok(appRoot.includes("throw new InstalledPluginUiRequiredError('agents');"));
    assert.ok(appRoot.includes('Open Otto Plugins'));

    const infoPanel = readFileSync(resolve(SRC_DIR, 'modules/panels/InfoPanel.svelte'), 'utf8');
    assert.ok(infoPanel.includes("loadAgentEmbed('attachIssue', () => import('../agents/AttachIssue.svelte'))"));
  });

  it('runs LIVE installedPluginAbi().buildStart(), resolveId, facade redirection, and generateBundle guards for ALL 21/21 strict packages on a328620e', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    assert.equal(Object.keys(manifests).length, 21);

    withStrictEnv(ALL_20_STRICT_SLUGS, manifests, () => {
      const plugin = installedPluginAbi(UI_DIR);
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      let emitted = 0;
      const ctx = {
        error(msg) { throw new Error(msg); },
        emitFile() { return `ref-${++emitted}`; },
      };
      plugin.buildStart.call(ctx);
      assert.ok(emitted > 50, `expected >50 host ABI facades emitted, got ${emitted}`);

      const pages = resolve(SRC_DIR, 'shell/pages.svelte.ts');
      const appRoot = resolve(SRC_DIR, 'App.svelte');
      const installShell = resolve(SRC_DIR, 'shell/installShell.svelte.ts');
      const overlays = resolve(SRC_DIR, 'shell/overlays.svelte.ts');
      const infoPanel = resolve(SRC_DIR, 'modules/panels/InfoPanel.svelte');
      const rightPanel = resolve(SRC_DIR, 'shell/RightPanel.svelte');
      const convBarrel = resolve(SRC_DIR, 'modules/agents/conversation/index.ts');

      // Pages & room/share routes
      assert.equal(plugin.resolveId.handler('../modules/agents/AgentsPage.svelte', pages), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('./modules/share/SharePage.svelte', appRoot), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/share/SharePage.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/containers/ContainersPage.svelte', pages), '\0virtual:otto-required-installed-ui:containers');
      assert.equal(plugin.resolveId.handler('../modules/kubernetes/KubernetesPage.svelte', pages), '\0virtual:otto-required-installed-ui:kubernetes');
      assert.equal(plugin.resolveId.handler('./RoomsRoute.svelte', pages), '\0virtual:otto-required-installed-ui:rooms');
      assert.equal(plugin.resolveId.handler('./modules/rooms/RoomGuest.svelte', appRoot), '\0virtual:otto-required-installed-ui:rooms');
      assert.equal(plugin.resolveId.handler('./modules/rooms/RoomHost.svelte', appRoot), '\0virtual:otto-required-installed-ui:rooms');

      // Agents terminal/PTY mode (agentConversation), overlays, InfoPanel, and embedded API panel
      assert.equal(plugin.resolveId.handler('../modules/agents/conversation/ConversationView.svelte', installShell), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/agents/Handover.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/agents/AttachIssue.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../agents/AttachIssue.svelte', infoPanel), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/agents/AttachProductStory.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/agents/NewSession.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/agents/ShareModal.svelte', overlays), '\0virtual:otto-required-installed-ui:agents');
      assert.equal(plugin.resolveId.handler('../modules/api/ApiPanel.svelte', rightPanel), '\0virtual:otto-required-installed-ui:api');

      // Cross-package ABI facades (threads -> ConversationView, rooms -> conversation/index -> ConversationView, workflows -> SessionView)
      assert.equal(plugin.resolveId.handler('./ConversationView.svelte', convBarrel), '\0virtual:otto-installed-agent-conversation');
      const convFacade = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@otto/host/modules/agents/conversation/ConversationView.svelte');
      const convCode = plugin.load(convFacade);
      assert.ok(convCode?.includes("loadInstalledPluginEmbed('agents', 'agentConversation', 'default')"));
      assert.ok(convCode?.includes("new InstalledPluginUiRequiredError('agents')"));

      const sessionFacade = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@otto/host/modules/agents/SessionView.svelte');
      const sessionCode = plugin.load(sessionFacade);
      assert.ok(sessionCode?.includes("loadInstalledPluginEmbed('agents', 'agentSession', 'default')"));
      assert.ok(sessionCode?.includes("new InstalledPluginUiRequiredError('agents')"));

      // generateBundle rejects leaked native Agents/Containers/Kubernetes/Rooms modules
      for (const rel of [
        'modules/agents/AgentsPage.svelte',
        'modules/agents/SessionView.svelte',
        'modules/agents/conversation/ConversationView.svelte',
        'modules/agents/Handover.svelte',
        'modules/agents/AttachIssue.svelte',
        'modules/share/SharePage.svelte',
        'modules/containers/ContainersPage.svelte',
        'modules/kubernetes/KubernetesPage.svelte',
        'shell/RoomsRoute.svelte',
        'modules/rooms/RoomGuest.svelte',
        'modules/rooms/RoomHost.svelte',
        'modules/rooms/RoomLobby.svelte',
      ]) {
        const fakeBundle = {
          'assets/leak.js': { type: 'chunk', fileName: 'assets/leak.js', imports: [], moduleIds: [resolve(SRC_DIR, rel)] },
        };
        assert.throws(
          () => plugin.generateBundle.handler.call(ctx, {}, fakeBundle),
          /Strict installed UI still emitted a native entry/,
          `generateBundle must reject leaked native file ${rel}`,
        );
      }

      // generateBundle ALLOWS shared ABI utility modules pinned by home/agents/threads/rooms
      for (const sharedRel of [
        'modules/kubernetes/k8s-util.ts',
        'modules/kubernetes/monitor/monitor-util.ts',
        'modules/rooms/StartRoomModal.svelte',
        'modules/rooms/room-access.ts',
        'modules/rooms/room-window.ts',
        'modules/usage/limitsText.ts',
      ]) {
        const safeBundle = {
          'assets/shared.js': { type: 'chunk', fileName: 'assets/shared.js', imports: [], moduleIds: [resolve(SRC_DIR, sharedRel)] },
        };
        // Only test the native-entry retention check (not full asset emission which requires real facade getFileName)
        let threwRetention = false;
        try {
          plugin.generateBundle.handler.call({ ...ctx, getFileName: () => 'assets/facade.js', emitFile: () => 'ref' }, {}, safeBundle);
        } catch (err) {
          if (String(err).includes('Strict installed UI still emitted a native entry')) threwRetention = true;
        }
        assert.equal(threwRetention, false, `shared ABI module ${sharedRel} must remain allowed`);
      }
    });
  });

  it('causes ZERO source.hostInputs SHA-256 regressions across all 21 manifests in a328620e', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    let checked = 0;
    const regressions = [];
    for (const [slug, mpath] of Object.entries(manifests)) {
      const m = JSON.parse(readFileSync(mpath, 'utf8'));
      for (const [spec, expected] of Object.entries(m.source?.hostInputs ?? {})) {
        if (expected === null || !spec.startsWith('@otto/host/')) continue;
        let rel = spec.slice('@otto/host/'.length);
        if (rel.endsWith('.webp?url')) rel = rel.slice(0, -4);
        const actual = sha256(realpathSync(resolve(SRC_DIR, rel)));
        checked++;
        if (actual !== expected) regressions.push({ slug, spec });
      }
    }
    assert.ok(checked > 1000, `expected >1000 hostInputs checked, got ${checked}`);
    assert.deepEqual(regressions, [], 'zero hostInputs ABI regressions allowed');
  });
});
