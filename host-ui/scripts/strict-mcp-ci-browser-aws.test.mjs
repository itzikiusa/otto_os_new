import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  EDITION_STRICT_OMISSION_SLUGS,
  filterEditionPrefetchKeys,
  panelPluginRoute,
  resolveEditionPanel,
  resolveEditionRoute,
} from '../src/lib/editionRouteResolution.ts';
import { installedPluginAbi } from './installed-plugin-abi.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');
const MANIFEST_MAP_PATH = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');

const STRICT_13_SLUGS = [
  'ide', 'api', 'personal-agents', 'connectors', 'git', 'workflows', 'vault', 'product',
  'mcp', 'ci', 'browser', 'aws',
];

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

describe('desktop-426: MCP, CI, Browser, and AWS strict installed-only exclusions on a328620e', () => {
  it('registers mcp, ci, browser, aws in EDITION_STRICT_OMISSION_SLUGS and enforces disabled/installed_only policy + recovery routes', () => {
    for (const slug of ['mcp', 'ci', 'browser', 'aws']) {
      assert.ok(EDITION_STRICT_OMISSION_SLUGS.includes(slug), `${slug} must be in EDITION_STRICT_OMISSION_SLUGS`);
    }
    const basic = { compatibility_fallback: false, choices: {} };
    for (const route of ['mcp', 'ci', 'browser', 'aws']) {
      const dec = resolveEditionRoute(basic, route);
      assert.equal(dec.state, 'disabled', `${route} must be disabled in Basic`);
      assert.equal(dec.slug, route);
      assert.equal(dec.recoveryRoute, `settings/plugins/otto/${route}`);
      assert.ok(dec.disabledMessage?.includes(route));
    }
    const selected = { compatibility_fallback: false, choices: { mcp: true, ci: true, browser: true, aws: true } };
    for (const route of ['mcp', 'ci', 'browser', 'aws']) {
      const dec = resolveEditionRoute(selected, route);
      assert.equal(dec.state, 'installed_only');
      assert.equal(dec.recoveryRoute, `settings/plugins/otto/${route}`);
      assert.equal(dec.disabledMessage, null);
    }
    assert.deepEqual(
      filterEditionPrefetchKeys({ compatibility_fallback: false, choices: { mcp: true, browser: true } }, ['mcp', 'ci', 'browser', 'aws', 'settings']),
      ['mcp', 'browser', 'settings'],
    );
  });

  it('resolves Browser/API/Git right-panel edition policy and recovery routes without clearing saved tab state', () => {
    assert.equal(panelPluginRoute('browserV1'), 'browser');
    assert.equal(panelPluginRoute('browserV2'), 'browser');
    assert.equal(panelPluginRoute('api'), 'api');
    assert.equal(panelPluginRoute('git'), 'git');
    assert.equal(panelPluginRoute('files'), null);

    const basic = { compatibility_fallback: false, choices: {} };
    for (const key of ['browserV1', 'browserV2']) {
      const dec = resolveEditionPanel(basic, key);
      assert.equal(dec?.state, 'disabled');
      assert.equal(dec?.recoveryRoute, 'settings/plugins/otto/browser');
    }
    const enabled = { compatibility_fallback: false, choices: { browser: true } };
    assert.equal(resolveEditionPanel(enabled, 'browserV1')?.state, 'installed_only');
    assert.equal(resolveEditionPanel(enabled, 'browserV2')?.state, 'installed_only');
    assert.equal(resolveEditionPanel(basic, 'files'), null);

    const rp = readFileSync(resolve(SRC_DIR, 'shell/RightPanel.svelte'), 'utf8');
    assert.ok(rp.includes('panelPluginRoute(key)') && rp.includes('pluginRecoveryRoute(route)'));
    assert.ok(rp.includes('resolveEditionPanel(auth.meta?.first_party_profile, key)'));
    assert.ok(rp.includes('Open Otto Plugins'));
    assert.ok(rp.includes('if (!(e instanceof InstalledPluginUiRequiredError)) reloadForStaleChunk();'));
    // Saved state maps (openTabs, LS_PICKS, failedNotesDrafts) are never wiped on missing/disabled panel.
    assert.ok(!rp.includes('failedNotesDrafts.clear()'));
    assert.ok(!rp.includes('rightPanel.closeTab'));
  });

  it('runs LIVE installedPluginAbi().buildStart(), resolveId, load, and generateBundle guards for all 13 strict packages on a328620e', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    withStrictEnv(STRICT_13_SLUGS, manifests, () => {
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
      const installShell = resolve(SRC_DIR, 'shell/installShell.svelte.ts');
      const rightPanel = resolve(SRC_DIR, 'shell/RightPanel.svelte');
      const settings = resolve(SRC_DIR, 'modules/settings/Settings.svelte');

      // 4 route entries + 4 Browser embed/port entries all redirect to REQUIRED_UI_ID.
      assert.equal(plugin.resolveId.handler('../modules/mcp/McpPage.svelte', pages), '\0virtual:otto-required-installed-ui:mcp');
      assert.equal(plugin.resolveId.handler('../modules/ci/CiPage.svelte', pages), '\0virtual:otto-required-installed-ui:ci');
      assert.equal(plugin.resolveId.handler('../modules/aws/AwsPage.svelte', pages), '\0virtual:otto-required-installed-ui:aws');
      assert.equal(plugin.resolveId.handler('../modules/browser/BrowserView.svelte', pages), '\0virtual:otto-required-installed-ui:browser');
      assert.equal(plugin.resolveId.handler('../modules/browser/BrowserView.svelte', installShell), '\0virtual:otto-required-installed-ui:browser');
      assert.equal(plugin.resolveId.handler('../modules/panels/BrowserPanel.svelte', rightPanel), '\0virtual:otto-required-installed-ui:browser');
      assert.equal(plugin.resolveId.handler('../modules/panels/BrowserPanelV2.svelte', rightPanel), '\0virtual:otto-required-installed-ui:browser');
      assert.equal(plugin.resolveId.handler('./BrowserSettings.svelte', settings), '\0virtual:otto-required-installed-ui:browser');

      // Verify virtual required-UI module throws InstalledPluginUiRequiredError with exact slug for recovery.
      for (const slug of ['mcp', 'ci', 'browser', 'aws']) {
        const code = plugin.load(`\0virtual:otto-required-installed-ui:${slug}`);
        assert.ok(code?.includes(`throw new InstalledPluginUiRequiredError(${JSON.stringify(slug)})`));
      }

      // Verify generateBundle catches ANY leaked native source under mcp/ci/browser/aws or Browser embeds.
      const leakedFiles = [
        'modules/mcp/ApprovalsTab.svelte',
        'modules/ci/jenkins/JenkinsView.svelte',
        'modules/browser/live/RemoteLiveView.svelte',
        'modules/panels/BrowserPanel.svelte',
        'modules/panels/BrowserPanelV2.svelte',
        'modules/settings/BrowserSettings.svelte',
        'modules/aws/AthenaView.svelte',
      ];
      for (const rel of leakedFiles) {
        const fakeBundle = {
          'assets/leak.js': { type: 'chunk', fileName: 'assets/leak.js', imports: [], moduleIds: [resolve(SRC_DIR, rel)] },
        };
        assert.throws(
          () => plugin.generateBundle.handler.call(ctx, {}, fakeBundle),
          /Strict installed UI still emitted a native entry/,
          `generateBundle must reject leaked native file ${rel}`,
        );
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
