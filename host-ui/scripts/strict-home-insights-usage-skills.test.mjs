import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  EDITION_STRICT_OMISSION_SLUGS,
  filterEditionPrefetchKeys,
  resolveEditionRoute,
  resolveEditionStartupDefault,
} from '../src/lib/editionRouteResolution.ts';
import { INSTALLED_PLUGIN_ABI_FACADE_ID, installedPluginAbi } from './installed-plugin-abi.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');
const MANIFEST_MAP_PATH = '/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json';
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');
const facadeKey = (specifier) => createHash('sha256').update(specifier).digest('hex').slice(0, 16);

const STRICT_17_SLUGS = [
  'ide', 'api', 'personal-agents', 'connectors', 'git', 'workflows', 'vault', 'product',
  'mcp', 'ci', 'browser', 'aws',
  'home', 'insights', 'usage', 'skills-lab',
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

describe('desktop-427: Home, Insights, Usage, and Skills Lab strict installed-only exclusions on a328620e', () => {
  it('registers home, insights, usage, skills-lab in EDITION_STRICT_OMISSION_SLUGS and gates sidebar/startup/palette seams', () => {
    for (const slug of ['home', 'insights', 'usage', 'skills-lab']) {
      assert.ok(EDITION_STRICT_OMISSION_SLUGS.includes(slug), `${slug} must be in EDITION_STRICT_OMISSION_SLUGS`);
    }
    const basic = { compatibility_fallback: false, choices: {} };
    for (const [route, expectedSlug] of [['home', 'home'], ['insights', 'insights'], ['usage', 'usage'], ['skills-eval', 'skills-lab']]) {
      const dec = resolveEditionRoute(basic, route);
      assert.equal(dec.state, 'disabled', `${route} must be disabled in Basic`);
      assert.equal(dec.slug, expectedSlug);
      assert.equal(dec.recoveryRoute, `settings/plugins/otto/${expectedSlug}`);
    }
    assert.equal(resolveEditionStartupDefault(basic, 'threads'), undefined);
    assert.equal(resolveEditionStartupDefault({ compatibility_fallback: false, choices: { threads: true } }, 'threads'), 'threads');
    assert.deepEqual(
      filterEditionPrefetchKeys({ compatibility_fallback: false, choices: { home: true, usage: true } }, ['home', 'insights', 'usage', 'skills-eval', 'settings']),
      ['home', 'usage', 'settings'],
    );

    const appRoot = readFileSync(resolve(SRC_DIR, 'App.svelte'), 'utf8');
    assert.ok(appRoot.includes('auth.me?.first_party_profile ?? auth.meta?.first_party_profile'));
    assert.ok(appRoot.includes('resolveEditionStartupDefault('));
    assert.ok(appRoot.includes("resolveEditionRoute(profile, firstSeg).state !== 'disabled'"));

    const palette = readFileSync(resolve(SRC_DIR, 'shell/paletteSources.svelte.ts'), 'utf8');
    assert.ok(palette.includes("resolveEditionRoute(auth.me?.first_party_profile ?? auth.meta?.first_party_profile, target).state !== 'disabled'"));
  });

  it('runs LIVE installedPluginAbi().buildStart(), resolveId, facade ownership, and generateBundle guards for all 17 strict packages on a328620e', () => {
    const manifests = JSON.parse(readFileSync(MANIFEST_MAP_PATH, 'utf8'));
    withStrictEnv(STRICT_17_SLUGS, manifests, () => {
      const plugin = installedPluginAbi(UI_DIR);
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      let emitted = 0;
      const ctx = {
        error(msg) { throw new Error(msg); },
        emitFile() { return `ref-${++emitted}`; },
      };
      plugin.buildStart.call(ctx);
      assert.ok(emitted > 50);

      const pages = resolve(SRC_DIR, 'shell/pages.svelte.ts');
      assert.equal(plugin.resolveId.handler('../modules/home/HomePage.svelte', pages), '\0virtual:otto-required-installed-ui:home');
      assert.equal(plugin.resolveId.handler('../modules/insights/InsightsPage.svelte', pages), '\0virtual:otto-required-installed-ui:insights');
      assert.equal(plugin.resolveId.handler('../modules/usage/UsagePage.svelte', pages), '\0virtual:otto-required-installed-ui:usage');
      assert.equal(plugin.resolveId.handler('../modules/skills-lab/SkillsLabPage.svelte', pages), '\0virtual:otto-required-installed-ui:skills-lab');

      // Shared facade ownership for Home (MCP inbox link) and Usage (Threads usage sheet + shared limitsText).
      const homeInboxFacade = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@otto/host/modules/home/LazyNeedsYouLink.svelte');
      const homeFacadeCode = plugin.load(homeInboxFacade);
      assert.ok(homeFacadeCode?.includes('lib/home/InstalledNeedsYouLink.svelte'), 'strictHome must point MCP facade to InstalledNeedsYouLink');

      const threadLazy = resolve(SRC_DIR, 'modules/threads/threadLazy.svelte.ts');
      assert.equal(plugin.resolveId.handler('../usage/UsagePage.svelte', threadLazy), '\0virtual:otto-installed-usage-sheet');
      const usageSheetFacade = INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey('@otto/host/modules/usage/UsagePage.svelte');
      const usageFacadeCode = plugin.load(usageSheetFacade);
      assert.ok(usageFacadeCode?.includes("loadInstalledPluginEmbed('usage', 'usageSheet', 'default')"));
      assert.ok(usageFacadeCode?.includes("new InstalledPluginUiRequiredError('usage')"));

      // generateBundle rejects leaked native Home/Insights/Usage/SkillsLab modules while allowing USAGE_SHARED_SOURCES.
      for (const rel of [
        'modules/home/HomePage.svelte',
        'modules/home/home.svelte.ts',
        'modules/insights/InsightsPage.svelte',
        'modules/usage/UsagePage.svelte',
        'modules/skills-lab/SkillsLabPage.svelte',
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

      // When mcp is NOT strict, strictHome still replaces ApprovalsTab -> LazyNeedsYouLink with OPTIONAL_HOME_INBOX_ID.
      withStrictEnv(['home'], manifests, () => {
        const homeOnly = installedPluginAbi(UI_DIR);
        homeOnly.configResolved({ root: UI_DIR, command: 'build', env: {} });
        let n = 0;
        homeOnly.buildStart.call({ error(m) { throw new Error(m); }, emitFile() { return `r-${++n}`; } });
        const approvals = resolve(SRC_DIR, 'modules/mcp/ApprovalsTab.svelte');
        assert.equal(homeOnly.resolveId.handler('../home/LazyNeedsYouLink.svelte', approvals), '\0virtual:otto-optional-home-inbox');
        assert.equal(homeOnly.load('\0virtual:otto-optional-home-inbox'), 'export default null;');
      });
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
