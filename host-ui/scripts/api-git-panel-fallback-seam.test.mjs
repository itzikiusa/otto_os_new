import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { installedPluginAbi } from './installed-plugin-abi.ts';

const UI_DIR = fileURLToPath(new URL('..', import.meta.url));
const SRC_DIR = resolve(UI_DIR, 'src');

describe('desktop-421: API & Git panel fallback seam closure (0 reload loops, required consumers intact)', () => {
  it('suppresses reloadForStaleChunk() on InstalledPluginUiRequiredError in RightPanel.svelte', () => {
    const rp = readFileSync(resolve(SRC_DIR, 'shell/RightPanel.svelte'), 'utf8');
    assert.ok(rp.includes('if (!(e instanceof InstalledPluginUiRequiredError)) reloadForStaleChunk();'));
    assert.ok(rp.includes('e instanceof InstalledPluginUiRequiredError ? e.message : loadErrorText(e)'));
  });

  it('replaces ApiPanel (RightPanel), GitPanel (RightPanel), GitAccounts (Settings), and Threads Git adapters under strict api+git', () => {
    const manifests = JSON.parse(readFileSync('/private/tmp/otto-wails-manifests-7445847f.4tmzt3f8/content-addressed-manifests.json', 'utf8'));
    const saved = {};
    const setEnv = (k, v) => { saved[k] = process.env[k]; process.env[k] = v; };
    try {
      setEnv('OTTO_STRICT_INSTALLED_UI', 'api,git');
      for (const [slug, mpath] of Object.entries(manifests)) {
        setEnv(`OTTO_INSTALLED_${slug.toUpperCase().replaceAll('-', '_')}_UI_ABI_MANIFEST`, mpath);
      }
      const plugin = installedPluginAbi();
      plugin.configResolved({ root: UI_DIR, command: 'build', env: {} });
      let n = 0;
      plugin.buildStart.call({ error(m) { throw new Error(m); }, emitFile() { return `r-${++n}`; } });

      const rp = resolve(SRC_DIR, 'shell/RightPanel.svelte');
      const settings = resolve(SRC_DIR, 'modules/settings/Settings.svelte');
      const threadDetails = resolve(SRC_DIR, 'modules/threads/ThreadDetailsCard.svelte');
      const threadCommit = resolve(SRC_DIR, 'modules/threads/ThreadCommitSheet.svelte');

      assert.equal(plugin.resolveId.handler('../modules/api/ApiPanel.svelte', rp), '\0virtual:otto-required-installed-ui:api');
      assert.equal(plugin.resolveId.handler('../modules/git/GitPanel.svelte', rp), '\0virtual:otto-required-installed-ui:git');
      assert.equal(plugin.resolveId.handler('../git/GitAccounts.svelte', settings), '\0virtual:otto-required-installed-ui:git');
      assert.ok(String(plugin.resolveId.handler('../git/CreatePr.svelte', threadDetails)).endsWith('lib/installed-git/ThreadCreatePr.svelte'));
      assert.ok(String(plugin.resolveId.handler('../git/pushFlow', threadDetails)).endsWith('lib/installed-git/threadPush.ts'));
      assert.ok(String(plugin.resolveId.handler('../git/CommitCard.svelte', threadCommit)).endsWith('lib/installed-git/ThreadCommitCard.svelte'));
    } finally {
      for (const [k, v] of Object.entries(saved)) {
        if (v === undefined) delete process.env[k]; else process.env[k] = v;
      }
    }
  });
});
