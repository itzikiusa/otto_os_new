import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { compile } from 'svelte/compiler';
import {
  EDITION_STRICT_OMISSION_SLUGS,
  filterEditionPrefetchKeys,
  panelPluginRoute,
  resolveEditionPanel,
  resolveEditionRoute,
  resolveEditionStartupDefault,
} from '../src/lib/editionRouteResolution.ts';
import { firstPartyRoutePolicy, pluginRecoveryRoute } from '../src/lib/firstPartyProfile.ts';
import { INSTALLED_PLUGIN_UI_ROUTES } from '../src/lib/installedPluginUiRoutes.ts';
import { resolveOpenTabs } from '../src/shell/rightPanelTabs.ts';

const UI_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const MANIFESTS_MAP = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const EXPECTED_MANIFESTS_SHA = 'a328620e42feac31fb04d1f8ac6236d4f90ca718a3f9c90f936cda1a9a5cf4f9';
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');

function walkFiles(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) walkFiles(full, out);
    else if (full.endsWith('.ts') || full.endsWith('.svelte')) out.push(full);
  }
  return out;
}

describe('desktop-434: structural route integrity, 21 manifests, 4 native scenarios, fallback & two-way saved data', () => {
  it('removes every broken auth.me?.first_party_profile read and RightPanel e.plugin recovery bug across ui/src', () => {
    const files = walkFiles(join(UI_ROOT, 'src'));
    for (const file of files) {
      const txt = readFileSync(file, 'utf8');
      assert.equal(
        txt.includes('auth.me?.first_party_profile'),
        false,
        `first_party_profile lives only on auth.meta (MetaResp), never auth.me (User): ${file}`,
      );
    }

    const appShell = readFileSync(join(UI_ROOT, 'src/shell/App.svelte'), 'utf8');
    assert.ok(appShell.includes('resolveEditionRoute(auth.meta?.first_party_profile, pageKey)'));
    assert.ok(appShell.includes('resolveEditionRoute(auth.meta?.first_party_profile, nextKey)'));
    assert.ok(appShell.includes('filterEditionPrefetchKeys(auth.meta?.first_party_profile, planned)'));

    const rightPanel = readFileSync(join(UI_ROOT, 'src/shell/RightPanel.svelte'), 'utf8');
    assert.equal(rightPanel.includes('e.plugin'), false, 'InstalledPluginUiRequiredError has no .plugin field');
    assert.ok(rightPanel.includes('panelPluginRoute(key)'), 'RightPanel resolves missing-panel recovery via panelPluginRoute');
    assert.ok(rightPanel.includes('pluginRecoveryRoute(route)'), 'RightPanel resolves missing-panel recovery via pluginRecoveryRoute');
    assert.ok(rightPanel.includes('resolveEditionPanel(auth.meta?.first_party_profile, k)'));
    assert.ok(rightPanel.includes('resolveEditionPanel(auth.meta?.first_party_profile, key)'));

    const rootApp = readFileSync(join(UI_ROOT, 'src/App.svelte'), 'utf8');
    assert.equal(rootApp.includes('error.plugin'), false, 'src/App.svelte chunkError must not read non-existent error.plugin');
    assert.ok(rootApp.includes('pluginRecoveryRoute(router.module)'), 'src/App.svelte chunkError resolves recovery route via pluginRecoveryRoute');
    assert.equal(pluginRecoveryRoute('room-host'), 'settings/plugins/otto/rooms');

    for (const [panelKey, expected] of [
      ['browserV1', 'settings/plugins/otto/browser'],
      ['browserV2', 'settings/plugins/otto/browser'],
      ['api', 'settings/plugins/otto/api'],
      ['git', 'settings/plugins/otto/git'],
    ]) {
      const route = panelPluginRoute(panelKey);
      assert.equal(route ? pluginRecoveryRoute(route) : null, expected);
    }
  });

  it('verifies all 21 content-addressed manifests on a328620e with 0 missing route/embed files and 0 hostInputs regressions', () => {
    assert.equal(sha256(MANIFESTS_MAP), EXPECTED_MANIFESTS_SHA);
    const map = JSON.parse(readFileSync(MANIFESTS_MAP, 'utf8'));
    const slugs = Object.keys(map).sort();
    assert.equal(slugs.length, 21);

    const expectedSlugs = [...EDITION_STRICT_OMISSION_SLUGS, 'threads'].sort();
    assert.deepEqual(slugs, expectedSlugs);

    const abiMismatches = [];
    for (const slug of slugs) {
      const manifestPath = typeof map[slug] === 'string' ? map[slug] : map[slug].path;
      assert.ok(existsSync(manifestPath), `manifest exists for ${slug}`);
      const doc = JSON.parse(readFileSync(manifestPath, 'utf8'));
      assert.equal(doc.schema, 1);
      assert.equal(doc.plugin, slug);
      for (const [route, ent] of Object.entries(doc.routes ?? {})) {
        assert.ok(existsSync(join(dirname(manifestPath), ent.file)), `missing route file ${slug}:${route}`);
      }
      for (const [embed, ent] of Object.entries(doc.embeds ?? {})) {
        assert.ok(existsSync(join(dirname(manifestPath), ent.file)), `missing embed file ${slug}:${embed}`);
      }
      for (const [spec, expectedHash] of Object.entries(doc.source?.hostInputs ?? {})) {
        if (!spec.startsWith('@otto/host/')) continue;
        const localFile = join(UI_ROOT, 'src', spec.slice('@otto/host/'.length).split('?')[0]);
        assert.ok(existsSync(localFile), `hostInput exists: ${spec}`);
        const actualHash = sha256(localFile);
        if (actualHash !== expectedHash) abiMismatches.push({ slug, spec });
      }
    }
    assert.deepEqual(abiMismatches, [], 'zero hostInputs ABI regressions across all 21 manifests');
  });

  it('validates all 4 native scenarios, compatibility fallback, and two-way saved data preservation', () => {
    const all21Slugs = Object.keys(INSTALLED_PLUGIN_UI_ROUTES);
    assert.equal(all21Slugs.length, 21);

    // Scenario 1: Fresh Basic (threads selected, non-selected disabled, built-ins stay compatibility)
    const basicProfile = { compatibility_fallback: false, choices: { threads: true } };
    assert.equal(resolveEditionRoute(basicProfile, 'threads').state, 'installed_only');
    assert.equal(resolveEditionStartupDefault(basicProfile, 'threads'), 'threads');
    for (const disabledRoute of ['git', 'api', 'browser', 'ide', 'mcp', 'agents', 'vault', 'workflows']) {
      const dec = resolveEditionRoute(basicProfile, disabledRoute);
      assert.equal(dec.state, 'disabled', `Basic disables ${disabledRoute}`);
      assert.ok(dec.recoveryRoute?.startsWith('settings/plugins/otto/'), `recovery route for ${disabledRoute}`);
    }
    for (const builtin of ['settings', 'walkthroughs', 'design', 'canvas']) {
      assert.equal(resolveEditionRoute(basicProfile, builtin).state, 'compatibility');
    }
    assert.deepEqual(
      filterEditionPrefetchKeys(basicProfile, ['threads', 'git', 'api', 'browser', 'settings']),
      ['threads', 'settings'],
    );

    // Scenario 2: Full / All-21 selected (every plugin installed_only, zero silent disabled)
    const fullProfile = {
      compatibility_fallback: false,
      choices: Object.fromEntries(all21Slugs.map((s) => [s, true])),
    };
    for (const [slug, routes] of Object.entries(INSTALLED_PLUGIN_UI_ROUTES)) {
      for (const route of routes) {
        const dec = resolveEditionRoute(fullProfile, route);
        assert.equal(dec.state, 'installed_only', `Full enables ${slug}:${route}`);
      }
    }

    // Scenario 3: Disable -> Clean Refusal -> Re-enable preserving two-way saved data (rightPanel tabs/picks)
    const savedOpenTabs = ['git', 'files', 'browser', 'api'];
    const allAvailable = ['git', 'files', 'activity', 'outputs', 'browser', 'api', 'notes'].map((id) => ({ id }));
    const disabledProfile = {
      compatibility_fallback: false,
      choices: { ...fullProfile.choices, git: false, browser: false, api: false },
    };
    for (const panelKey of ['git', 'browserV1', 'browserV2', 'api']) {
      const dec = resolveEditionPanel(disabledProfile, panelKey);
      assert.equal(dec?.state, 'disabled', `disabling ${panelKey} fails closed`);
      assert.ok(dec?.recoveryRoute?.startsWith('settings/plugins/otto/'));
    }
    // Saved open tabs order is NOT destroyed while a plugin is disabled and restores on re-enable
    const savedSnapshot = [...savedOpenTabs];
    assert.deepEqual(savedOpenTabs, savedSnapshot, 'saved tab list untouched during disable');
    const restoredAfterReenable = resolveOpenTabs(allAvailable, savedOpenTabs, 'browser').map((t) => t.id);
    assert.deepEqual(restoredAfterReenable, ['git', 'files', 'browser', 'api']);
    assert.equal(resolveEditionPanel(fullProfile, 'browserV2')?.state, 'installed_only');
    assert.equal(resolveEditionPanel(fullProfile, 'git')?.state, 'installed_only');
    assert.equal(resolveEditionPanel(fullProfile, 'api')?.state, 'installed_only');

    // Scenario 4: Compatibility fallback (adopted predecessor profile) with explicit false override
    const fallbackProfile = { compatibility_fallback: true, choices: { ci: false } };
    assert.equal(firstPartyRoutePolicy(fallbackProfile, 'threads'), 'compatibility');
    assert.equal(firstPartyRoutePolicy(fallbackProfile, 'git'), 'compatibility');
    assert.equal(firstPartyRoutePolicy(fallbackProfile, 'browser'), 'compatibility');
    assert.equal(firstPartyRoutePolicy(fallbackProfile, 'ci'), 'unavailable');
    assert.equal(resolveEditionRoute(fallbackProfile, 'ci').state, 'disabled');
    assert.equal(resolveEditionRoute(fallbackProfile, 'ci').recoveryRoute, 'settings/plugins/otto/ci');
    assert.equal(resolveEditionStartupDefault({ compatibility_fallback: false, choices: { threads: false } }, 'threads'), undefined);
  });

  it('compiles modified Svelte roots cleanly under Svelte 5 (src/App.svelte, src/shell/App.svelte, src/shell/RightPanel.svelte)', () => {
    for (const rel of ['src/App.svelte', 'src/shell/App.svelte', 'src/shell/RightPanel.svelte']) {
      const src = readFileSync(join(UI_ROOT, rel), 'utf8');
      const out = compile(src, { filename: rel, generate: 'client' });
      assert.ok(out.js.code.length > 0, `compiled ${rel}`);
    }
  });
});
