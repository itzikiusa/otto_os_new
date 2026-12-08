import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { EDITION_STRICT_OMISSION_SLUGS, filterEditionPrefetchKeys, resolveEditionRoute } from '../src/lib/editionRouteResolution.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');
const sha256 = (p) => createHash('sha256').update(readFileSync(p)).digest('hex');

describe('Edition-aware route resolution & 5-major strict omission slice (0 ABI regressions)', () => {
  it('enforces explicit disabled behavior for Basic / restricted editions across all 9 omitted packages while keeping built-ins accessible', () => {
    const basicProfile = { compatibility_fallback: false, choices: {} };
    for (const route of ['ide', 'api', 'personal-agents', 'scheduled-tasks', 'threads', 'connections', 'database', 'brokers', 'git', 'workflows', 'loops', 'vault', 'product']) {
      const dec = resolveEditionRoute(basicProfile, route);
      assert.equal(dec.state, 'disabled', `${route} must be disabled in Basic profile`);
      assert.ok(dec.slug, `${route} must resolve owning plugin slug`);
      assert.equal(dec.recoveryRoute, `settings/plugins/otto/${dec.slug}`);
      assert.ok(dec.disabledMessage?.includes(dec.slug));
    }
    for (const builtin of ['settings', 'help', 'walkthroughs']) {
      const dec = resolveEditionRoute(basicProfile, builtin);
      assert.equal(dec.state, 'compatibility', `built-in ${builtin} must stay accessible`);
      assert.equal(dec.disabledMessage, null);
    }
  });

  it('distinguishes installed_only (enabled without fallback), explicit choice=false disabled, and compatibility_fallback=true', () => {
    const customEdition = {
      compatibility_fallback: false,
      choices: { connectors: true, git: true, workflows: false, vault: true, product: false },
    };
    assert.equal(resolveEditionRoute(customEdition, 'database').state, 'installed_only');
    assert.equal(resolveEditionRoute(customEdition, 'connections').state, 'installed_only');
    assert.equal(resolveEditionRoute(customEdition, 'brokers').state, 'installed_only');
    assert.equal(resolveEditionRoute(customEdition, 'git').state, 'installed_only');
    assert.equal(resolveEditionRoute(customEdition, 'vault').state, 'installed_only');
    assert.equal(resolveEditionRoute(customEdition, 'workflows').state, 'disabled');
    assert.equal(resolveEditionRoute(customEdition, 'loops').state, 'disabled');
    assert.equal(resolveEditionRoute(customEdition, 'product').state, 'disabled');

    const compatProfile = { compatibility_fallback: true, choices: { git: false } };
    assert.equal(resolveEditionRoute(compatProfile, 'database').state, 'compatibility');
    assert.equal(resolveEditionRoute(compatProfile, 'git').state, 'disabled');
  });

  it('filters edition-disabled routes out of idle prefetch queue while preserving enabled and built-in routes', () => {
    const edition = { compatibility_fallback: false, choices: { git: true, vault: true } };
    const filtered = filterEditionPrefetchKeys(edition, ['settings', 'git', 'database', 'workflows', 'vault', 'product', 'walkthroughs']);
    assert.deepEqual(filtered, ['settings', 'git', 'vault', 'walkthroughs']);
    for (const slug of ['ide', 'api', 'personal-agents', 'connectors', 'git', 'workflows', 'vault', 'product']) {
      assert.ok(EDITION_STRICT_OMISSION_SLUGS.includes(slug), `expected ${slug} in EDITION_STRICT_OMISSION_SLUGS`);
    }
  });

  it('wires strict ApiPanel embed replacement in installed-plugin-abi.ts and edition gating in App.svelte', () => {
    const abiSrc = readFileSync(resolve(UI_DIR, 'scripts/installed-plugin-abi.ts'), 'utf8');
    assert.ok(abiSrc.includes("if (slug === 'api' && strictSlugs.has('api'))"));
    assert.ok(abiSrc.includes("const apiPanelSource = 'modules/api/ApiPanel.svelte';"));
    assert.ok(abiSrc.includes("replaceNativeEntry(resolve(source, apiPanelSource), resolve(source, 'shell/RightPanel.svelte'), REQUIRED_UI_ID + slug)"));
    const appSrc = readFileSync(resolve(SRC_DIR, 'shell/App.svelte'), 'utf8');
    assert.ok(appSrc.includes('resolveEditionRoute(auth.me?.first_party_profile, pageKey)'));
    assert.ok(appSrc.includes('filterEditionPrefetchKeys(auth.me?.first_party_profile, planned)'));
  });

  it('causes ZERO source.hostInputs SHA-256 regressions across all 21 manifests in a328620e', () => {
    const manifests = JSON.parse(readFileSync('/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json', 'utf8'));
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
    assert.ok(checked > 1000, `expected >1000 hostInputs verified across 21 manifests, got ${checked}`);
    assert.deepEqual(regressions, [], 'zero hostInputs ABI regressions allowed');
  });

  it('runs LIVE installedPluginAbi().buildStart() with zero errors against all 21 real a328620e manifests and 9 strict slugs', async () => {
    const { installedPluginAbi } = await import('./installed-plugin-abi.ts');
    const manifests = JSON.parse(readFileSync('/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json', 'utf8'));
    const saved = {};
    const setEnv = (k, v) => { saved[k] = process.env[k]; process.env[k] = v; };
    try {
      setEnv('OTTO_STRICT_INSTALLED_UI', 'ide,api,personal-agents,connectors,git,workflows,vault,product');
      setEnv('VITE_OTTO_STRICT_THREADS_PLUGIN', '1');
      for (const [slug, mpath] of Object.entries(manifests)) {
        setEnv(`OTTO_INSTALLED_${slug.toUpperCase().replaceAll('-', '_')}_UI_ABI_MANIFEST`, mpath);
      }
      const plugin = installedPluginAbi();
      plugin.configResolved({ root: UI_DIR, command: 'build', env: { VITE_OTTO_STRICT_THREADS_PLUGIN: '1' } });
      const emitted = [];
      const ctx = {
        error(msg) { throw new Error(msg); },
        emitFile(f) { emitted.push(f); return `ref-${emitted.length}`; },
      };
      plugin.buildStart.call(ctx);
      assert.ok(emitted.length > 50, `expected >50 host ABI facade chunks emitted, got ${emitted.length}`);
      const rp = resolve(SRC_DIR, 'shell/RightPanel.svelte');
      assert.equal(plugin.resolveId.handler('../modules/api/ApiPanel.svelte', rp), '\0virtual:otto-required-installed-ui:api');
      assert.equal(plugin.resolveId.handler('../modules/git/GitPanel.svelte', rp), '\0virtual:otto-required-installed-ui:git');
    } finally {
      for (const [k, v] of Object.entries(saved)) {
        if (v === undefined) delete process.env[k]; else process.env[k] = v;
      }
    }
  });
});
