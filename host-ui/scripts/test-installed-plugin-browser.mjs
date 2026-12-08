import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdirSync, readdirSync, readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { dirname, join, resolve } from 'node:path';
import { chromium, devices, webkit } from '@playwright/test';

const [hostArg, ...manifestArgs] = process.argv.slice(2);
if (!hostArg || !manifestArgs.length) {
  throw new Error('Usage: node test-installed-plugin-browser.mjs <host-dist> <plugin-manifest> [...]');
}
const host = resolve(hostArg);
const activeVersions = JSON.parse(process.env.OTTO_INSTALLED_UI_TEST_VERSIONS ?? '{}');
const actualOrigin = process.env.OTTO_INSTALLED_UI_TEST_ORIGIN;
const assetOrigin = process.env.OTTO_INSTALLED_UI_TEST_ASSET_ORIGIN;
const screenshots = process.env.OTTO_INSTALLED_UI_TEST_SCREENSHOTS;
const strictThreads = process.env.OTTO_INSTALLED_UI_TEST_STRICT_THREADS === '1';
if (actualOrigin) assert.match(actualOrigin, /^http:\/\/127\.0\.0\.1:[0-9]+$/);
if (assetOrigin) assert.match(assetOrigin, /^http:\/\/127\.0\.0\.1:[0-9]+$/);
if (screenshots) mkdirSync(screenshots, { recursive: true });
const fixtures = manifestArgs.map((arg) => {
  const path = resolve(arg);
  const bytes = readFileSync(path);
  const manifest = JSON.parse(bytes);
  const slug = manifest.plugin;
  const prefix = `/first-party-plugins/${slug}`;
  const version = activeVersions[slug] ?? 'v0.1.0';
  return { root: dirname(path), bytes, manifest, slug, version, prefix, packagePath: `${prefix}/${version}/ui/` };
});
const index = readFileSync(join(host, 'index.html'), 'utf8');
const map = readFileSync(join(host, 'otto-installed-plugin-import-map.json'), 'utf8');
const maps = JSON.parse(map).scopes;
const rust = readFileSync(new URL('../../crates/otto-ui-host/src/spa.rs', import.meta.url), 'utf8');
const policy = rust.match(/pub const SPA_CSP: &str = "([\s\S]*?)";/)[1].replace(/\\\s*\n\s*/g, ' ');
const hash = createHash('sha256').update(map).digest('base64');
const csp = policy.replace("script-src 'self'", `script-src 'self' 'sha256-${hash}'`);
const mediaTypes = {
  js: 'text/javascript', mjs: 'text/javascript', css: 'text/css', json: 'application/json',
  svg: 'image/svg+xml', png: 'image/png', webmanifest: 'application/manifest+json',
  woff: 'font/woff', woff2: 'font/woff2', wasm: 'application/wasm',
};

for (const { prefix, manifest } of fixtures) {
  const scope = maps[`${prefix}/`];
  assert.deepEqual(Object.keys(scope).sort(), [...manifest.hostModules].sort());
  for (const file of Object.values(scope)) {
    assert.match(file, /^\/assets\/[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.js$/);
    assert.ok(readFileSync(join(host, file.slice(1))).length > 0);
  }
}
const runtimeUrls = fixtures.map(({ prefix }) => maps[`${prefix}/`]['svelte/internal/client']);
assert.equal(new Set(runtimeUrls).size, 1, 'All installed routes share the host Svelte facade');
if (strictThreads) {
  const assets = readdirSync(join(host, 'assets'));
  for (const component of ['ThreadsPage', 'EmbeddedRuntimeThread', 'ideRuntimeBridge']) {
    assert.ok(!assets.some((asset) => asset.startsWith(component)), `strict build included bundled ${component}`);
  }
}
const surfaces = {
  api: { path: 'api/fixture-api-request', selector: '.api-root', sourceChunk: 'ApiPage' },
  connections: { path: 'connections', selector: '.conn-root', sourceChunk: 'ConnectionsPage' },
  database: { path: 'database/con_click', selector: '.db-root', sourceChunk: 'DatabasePage' },
  brokers: { path: 'brokers/brc_fixture', selector: '.brokers-root', sourceChunk: 'BrokersPage' },
  git: { path: 'git/rep_otto/graph', selector: '.gitpage', sourceChunk: 'GitPage' },
  ide: { path: 'ide?root=%2Ftmp%2Fotto-fixture&file=%2Ftmp%2Fotto-fixture%2Fmain.ts', selector: '[data-testid="ide-page"]', sourceChunk: 'IdePage' },
  workbench: { path: 'workbench', selector: '[data-testid="ide-page"]', sourceChunk: 'ScratchesRedirect' },
  'skills-eval': { path: 'skills-eval', selector: '[data-testid="lab-tabs"]', sourceChunk: 'SkillsLabPage' },
  threads: { path: 'threads', selector: '[data-testid="threads-page"]', sourceChunk: 'ThreadsPage' },
  browser: { path: 'browser', selector: '.browser', sourceChunk: 'BrowserView' },
  usage: { path: 'usage', selector: '.usage', sourceChunk: 'UsagePage' },
};

let mode = 'enabled';
let server;
let base = actualOrigin;
if (!actualOrigin) {
  // The default fixture exercises fallback without an app install or database.
  server = createServer(async (request, reply) => {
    const { pathname: path, search } = new URL(request.url, 'http://fixture');
    if (path === '/') {
      const enabled = mode !== 'disabled';
      const html = enabled
        ? index.replace('<head>', `<head><script type="importmap" id="otto-installed-plugin-map">${map}</script>`)
        : index;
      reply.writeHead(200, { 'Content-Type': 'text/html', 'Content-Security-Policy': enabled ? csp : policy }).end(html);
      return;
    }
    for (const fixture of fixtures) {
      const { prefix, packagePath, slug, version, manifest, bytes, root } = fixture;
      if (assetOrigin && mode === 'enabled' && path.startsWith(`${prefix}/`)) {
        try {
          const upstream = await fetch(`${assetOrigin}${path}${search}`, { method: request.method, redirect: 'error', signal: AbortSignal.timeout(5000) });
          const body = Buffer.from(await upstream.arrayBuffer());
          for (const name of ['content-type', 'cache-control', 'etag', 'x-content-type-options']) {
            const value = upstream.headers.get(name);
            if (value !== null) reply.setHeader(name, value);
          }
          reply.writeHead(upstream.status).end(body);
        } catch {
          reply.writeHead(502).end();
        }
        return;
      }
      if (path === `${prefix}/active.json` && mode !== 'disabled') {
        const body = { plugin: slug, version, manifest: `${packagePath}manifest.json` };
        reply.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
        return;
      }
      if (!path.startsWith(packagePath)) continue;
      const file = path.slice(packagePath.length);
      if (file === 'manifest.json') {
        const body = mode === 'bad-abi'
          ? JSON.stringify({ ...manifest, source: { ...manifest.source, npmLockSha256: 'b'.repeat(64) } })
          : bytes;
        reply.writeHead(200, { 'Content-Type': 'application/json' }).end(body);
        return;
      }
      if (Object.hasOwn(manifest.assets, file)) {
        const contents = readFileSync(join(root, file));
        const digest = createHash('sha256').update(contents).digest('hex');
        assert.equal(digest, manifest.assets[file]);
        reply.writeHead(200, {
          'Content-Type': mediaTypes[file.split('.').at(-1)],
          'X-Content-Type-Options': 'nosniff',
          ETag: `W/"sha256-${digest}"`,
        }).end(request.method === 'HEAD' ? undefined : contents);
        return;
      }
    }
    if (/^\/[A-Za-z0-9._/-]+$/.test(path) && !path.split('/').includes('..')) {
      try {
        const bytes = readFileSync(join(host, path.slice(1)));
        const mime = mediaTypes[path.split('.').at(-1)] ?? 'application/octet-stream';
        reply.writeHead(200, { 'Content-Type': mime }).end(bytes);
        return;
      } catch { /* Serve fixture misses below. */ }
    }
    reply.writeHead(404).end();
  });
  await new Promise((ready) => server.listen(0, '127.0.0.1', ready));
  base = `http://127.0.0.1:${server.address().port}`;
}

async function exercise(browser, fixture, route, variant, profile) {
  mode = variant;
  const context = await browser.newContext(profile);
  try {
    await context.route('**/*', (request) => new URL(request.request().url()).origin === base ? request.continue() : request.abort());
    const page = await context.newPage();
    const responses = [];
    const failures = [];
    page.on('response', (reply) => responses.push([new URL(reply.url()).pathname, reply.status(), reply.request().method()]));
    page.on('pageerror', (error) => failures.push(error.message));
    page.on('console', (message) => {
      if (message.type() === 'error' && /import map|content security policy|requested module|does not provide an export/i.test(message.text())) {
        failures.push(message.text());
      }
    });
    await page.addInitScript(({ rtl, testApi }) => {
      localStorage.setItem('otto_mock', '1');
      localStorage.setItem('otto_direction', rtl ? 'rtl' : 'ltr');
      localStorage.setItem('otto_scheme', rtl ? 'dark' : 'light');
      // Supplement the app's in-memory mock with one Kafka and IDE fixture.
      let fetch = window.fetch.bind(window);
      Object.defineProperty(window, 'fetch', {
        get: () => fetch,
        set: (next) => {
          fetch = (input, init) => {
            const url = new URL(input instanceof Request ? input.url : input, location.href);
            const api = testApi && url.pathname.match(/^\/api\/v1\/workspaces\/([^/]+)\/api-client\/(requests\/summaries|requests\/fixture-api-request|history\/summaries)$/);
            if (api) {
              const summary = {
                id: 'fixture-api-request', name: 'Installed fixture request', workspace_id: api[1],
                method: 'GET', url: 'https://fixture.invalid/saved', collection_id: null,
                auth_type: 'none', has_ssh: false, agent_authored: false, position: 0,
                updated_at: '2026-12-05T00:00:00Z',
              };
              if (api[2] === 'history/summaries') return Promise.resolve(Response.json([]));
              if (api[2] === 'requests/summaries') return Promise.resolve(Response.json([summary]));
              return Promise.resolve(Response.json({ ...summary, headers: [], query: [], body_mode: 'none', body: '', auth: { type: 'none' } }));
            }
            if (/\/api\/v1\/workspaces\/[^/]+\/brokers\/clusters$/.test(url.pathname)) {
              return Promise.resolve(Response.json([{
                id: 'brc_fixture', name: 'Fixture Kafka', workspace_id: 'wsp_otto',
                bootstrap_servers: '127.0.0.1:9', security_protocol: 'PLAINTEXT',
                environment: 'dev', read_only: true,
              }]));
            }
            if (url.pathname.endsWith('/brokers/clusters/brc_fixture/overview')) {
              return Promise.resolve(Response.json({ cluster_id: 'fixture', brokers: [], topic_count: 0, internal_topic_count: 0, partition_count: 0, consumer_group_count: 0 }));
            }
            const root = '/tmp/otto-fixture';
            const path = `${root}/main.ts`;
            const scratches = '/tmp/otto-scratches';
            if (url.pathname === '/api/v1/scratches') return Promise.resolve(Response.json({ root: scratches }));
            if (url.pathname === '/api/v1/ide/fs/tree' && url.searchParams.get('root') === scratches) {
              return Promise.resolve(Response.json({ root: scratches, path: scratches, entries: [] }));
            }
            if (url.pathname === '/api/v1/ide/fs/tree' && url.searchParams.get('root') === root) {
              return Promise.resolve(Response.json({ root, path: root, entries: [{ name: 'main.ts', path, kind: 'file' }] }));
            }
            if (url.pathname === '/api/v1/ide/fs/file' && url.searchParams.get('path') === path) {
              const content = 'export const fixtureMarker = "installed IDE";\n';
              return Promise.resolve(Response.json({ path, content, sha256: 'a'.repeat(64), size: content.length, language: 'typescript', line_count: 1, read_only: false, truncated: false }));
            }
            return next(input, init);
          };
        },
      });
    }, { rtl: Boolean(profile.isMobile), testApi: route === 'api' });

    const { path, selector, sourceChunk } = surfaces[route];
    const { manifest, prefix, packagePath } = fixture;
    const moduleUrl = packagePath + manifest.routes[route].file;
    const mappings = maps[`${prefix}/`];
    const router = mappings['@otto/host/lib/router.svelte.ts'];
    await page.goto(`${base}/#/${path}`, { waitUntil: 'domcontentloaded' });
    if (route === 'threads' && strictThreads && variant !== 'enabled') {
      for (const path of ['threads', 'workflows', 'personal-agents']) {
        await page.goto(`${base}/#/${path}`, { waitUntil: 'domcontentloaded' });
        await page.getByText('Install or update the Threads plugin to use this page.', { exact: true }).waitFor({ timeout: 15_000 });
      }
      assert.ok(!responses.some(([url]) => url === moduleUrl || url.startsWith('/assets/ThreadsPage-')));
      assert.deepEqual(failures, []);
      console.log(`Passed strict Threads dependency response for ${variant}`);
      return;
    }
    const surface = page.locator(selector).first();
    await surface.waitFor({ timeout: 15_000 });
    assert.equal(await surface.evaluate((node) => getComputedStyle(node).direction), profile.isMobile ? 'rtl' : 'ltr');
    if (route === 'skills-eval') {
      await page.getByRole('tab', { name: 'Review', exact: true }).click();
      await page.waitForURL('**/#/skills-eval/review');
    } else if (route === 'workbench') {
      await page.waitForURL(/#\/ide(?:\?|$)/);
      await page.getByTestId('ide-target-switcher').getByText('Scratches', { exact: true }).waitFor({ state: 'attached' });
    } else if (route === 'ide') {
      const editor = page.getByRole('textbox', { name: 'Code editor for main.ts', exact: true });
      await editor.waitFor();
      assert.match(await editor.innerText(), /fixtureMarker/);
      await page.waitForFunction(() => document.title.includes('otto-fixture — IDE'), undefined, { timeout: 3000 });
    } else if (route === 'database') {
      await page.getByRole('heading', { name: 'analytics clickhouse', exact: true }).waitFor();
    } else if (route === 'brokers') {
      await page.getByRole('heading', { name: 'Fixture Kafka', exact: true }).waitFor();
    } else if (route === 'git') {
      assert.equal(new URL(page.url()).hash, '#/git/rep_otto/graph');
    } else if (route === 'api') {
      const input = surface.getByRole('textbox', { name: 'Request URL', exact: true });
      await input.waitFor();
      await page.waitForFunction(() => document.querySelector('.api-root input[aria-label="Request URL"]')?.value === 'https://fixture.invalid/saved');
      assert.equal(new URL(page.url()).hash, '#/api/fixture-api-request');
      const readyMs = await page.evaluate(() => performance.now());
      console.log(`API Client ${profile.isMobile ? 'mobile' : 'desktop'} ${variant} initial saved request ready in ${readyMs.toFixed(1)} ms`);
      if (screenshots) await page.screenshot({ path: join(screenshots, `api-${profile.isMobile ? 'mobile-rtl-dark' : 'desktop-ltr-light'}-${variant}.png`) });
      await input.fill('https://fixture.invalid/edited');
      await input.press('End');
      if (!profile.isMobile) {
        // The API tab is intentionally hidden in the side panel while its full page is active.
        await page.evaluate(() => { location.hash = '#/agents'; });
        await page.waitForURL('**/#/agents');
        await surface.waitFor({ state: 'hidden', timeout: 6000 });
        const toggle = page.getByRole('button', { name: 'Side panel', exact: true }).first();
        if (await toggle.getAttribute('aria-expanded') !== 'true') await toggle.click();
        await page.getByTestId('rpanel-add-tab').click({ timeout: 6000 });
        await page.getByRole('menuitemcheckbox', { name: 'API', exact: true }).click({ timeout: 6000 });
        const panel = page.locator('.rpanel');
        await panel.getByRole('button', { name: 'Load request', exact: true }).waitFor();
        assert.equal(await panel.getByRole('textbox', { name: 'Request URL', exact: true }).inputValue(), 'https://fixture.invalid/edited');
        if (screenshots) await page.screenshot({ path: join(screenshots, `api-panel-${variant}.png`) });
        const open = panel.getByRole('button', { name: 'Open in API Client', exact: true });
        await open.evaluate((node) => node.addEventListener('click', () => performance.mark('api-warm-navigation'), { once: true }));
        await open.click();
        await page.waitForURL('**/#/api/fixture-api-request');
        assert.equal(await input.inputValue(), 'https://fixture.invalid/edited');
        const elapsed = await page.evaluate(() => performance.now() - performance.getEntriesByName('api-warm-navigation')[0].startTime);
        console.log(`API Client desktop ${variant} warm return ready in ${elapsed.toFixed(1)} ms`);
        const embedPath = packagePath + manifest.embeds.apiPanel.file;
        assert.equal(responses.some(([url, status]) => url === embedPath && (status === 200 || status === 304)), variant === 'enabled');
      }
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.waitForFunction(() => document.querySelector('.api-root input[aria-label="Request URL"]')?.value === 'https://fixture.invalid/edited');
      assert.equal(new URL(page.url()).hash, '#/api/fixture-api-request');
      // Measure the page's ready state inside the renderer, outside Playwright's
      // pointer targeting and browser navigation setup time.
      const samples = await page.evaluate(async (routerUrl) => {
        const { router } = await import(routerUrl);
        const waitFor = async (ready) => {
          const limit = performance.now() + 2000;
          while (!ready()) {
            if (performance.now() > limit) throw new Error('API Client interaction was not ready');
            await new Promise(requestAnimationFrame);
          }
        };
        const samples = [];
        for (let index = 0; index < 21; index++) {
          router.go('agents');
          await waitFor(() => !document.querySelector('.api-root'));
          const start = performance.now();
          router.go('api/fixture-api-request');
          await waitFor(() => {
            const editor = document.querySelector('.api-root input[aria-label="Request URL"]');
            return editor?.value === 'https://fixture.invalid/edited' && !editor.disabled && editor.getClientRects().length > 0;
          });
          if (index !== 0) samples.push(performance.now() - start);
        }
        return samples.sort((a, b) => a - b);
      }, router);
      console.log(`API Client ${profile.isMobile ? 'mobile' : 'desktop'} ${variant} warm navigation p50 ${samples[9].toFixed(1)} ms, p95 ${samples[18].toFixed(1)} ms, 20 samples`);
    }
    const fetched = (path, method = 'GET') => responses.some(([url, status, requestMethod]) =>
      url === path && requestMethod === method && (status === 200 || status === 304));
    assert.equal(fetched(moduleUrl), variant === 'enabled', JSON.stringify(responses.filter(([path]) => path.startsWith(prefix))));
    assert.equal(fetched(`${prefix}/active.json`), variant !== 'disabled');
    if (variant === 'enabled') {
      assert.ok(fetched(mappings['svelte/internal/client']) && fetched(router));
      assert.ok(manifest.styles.every((file) => fetched(`${packagePath}${file}`)));
      const sharedPart = await page.evaluate(async (path) => (await import(path)).router.parts[0].split('?')[0], router);
      assert.equal(sharedPart, route === 'workbench' ? 'ide' : route);
      assert.ok(!responses.some(([url]) => url.startsWith(`/assets/${sourceChunk}-`)));
      const connectors = fixtures.find(({ slug }) => slug === 'connectors');
      if (route === 'ide' && connectors) {
        const paths = [
          mappings['@otto/host/modules/database/handoff.svelte.ts'],
          connectors.packagePath + connectors.manifest.embeds.dbQueryHandoff.file,
        ];
        assert.equal(await page.evaluate(async (paths) => {
          const [ide, connectors] = await Promise.all(paths.map((path) => import(path)));
          return ide.dbHandoff === connectors.dbHandoff;
        }, paths), true, 'IDE and Connections share the DB query handoff');
      }
      if (route === 'threads' && strictThreads) {
        const urls = {
          host: mappings['@otto/host/lib/runtimeThreadPort.ts'],
          view: packagePath + manifest.embeds.runtimeThreadView.file,
          mention: packagePath + manifest.embeds.runtimeMentionMenu.file,
          port: packagePath + manifest.embeds.ideRuntimeBridge.file,
          store: packagePath + manifest.embeds.runtimeThreads.file,
        };
        const entries = [urls.view, urls.mention, urls.port];
        for (const [path, selector] of [['workflows', '[data-testid="wf-tab-runs"]'], ['personal-agents', '.pa-page']]) {
          await page.goto(`${base}/#/${path}`, { waitUntil: 'domcontentloaded' });
          await page.locator(selector).first().waitFor({ timeout: 15_000 });
          assert.ok(entries.every((url) => fetched(url, 'HEAD')), `${path} verifies the installed Threads exports`);
          assert.ok(entries.every((url) => !fetched(url)), `${path} leaves conversation code unloaded`);
        }
        const shared = await page.evaluate(async ({ host, view, mention, port, store }) => {
          const shared = await import(host);
          const installedPort = await shared.loadIdeRuntimeSessionPort();
          return (await shared.loadRuntimeThreadView()).default === (await import(view)).default
            && (await shared.loadRuntimeMentionMenu()).default === (await import(mention)).default
            && installedPort === (await import(port)).ideRuntimeBridge
            && installedPort.runtimeThreads === (await import(store)).runtimeThreads;
        }, urls);
        assert.equal(shared, true, 'Dependent pages share the installed renderer and store');
        assert.ok(entries.every((url) => fetched(url)), 'Using the facade loads the verified conversation code');
      }
    }
    if (route === 'browser') {
      const address = surface.getByRole('textbox', { name: 'Address', exact: true });
      await address.focus();
      await address.press('Escape');
      assert.equal(await address.evaluate((element) => element === document.activeElement), true);
      await page.goto(`${base}/#/settings/browser`, { waitUntil: 'domcontentloaded' });
      await page.getByText('The Browser module', { exact: true }).waitFor();
      assert.equal(fetched(packagePath + manifest.embeds.browserSettings.file), variant === 'enabled');
    }
    assert.deepEqual(failures, []);
    console.log(`Passed ${browser.browserType().name()} ${variant} ${profile.isMobile ? 'mobile RTL dark' : 'desktop LTR light'} ${route}`);
  } finally {
    await context.close();
  }
}

try {
  for (const [engine, profile] of [[chromium, {}], [webkit, devices['iPhone 14']]]) {
    const browser = await engine.launch();
    try {
      for (const fixture of fixtures) {
        for (const route of Object.keys(fixture.manifest.routes)) await exercise(browser, fixture, route, 'enabled', profile);
        if (!actualOrigin && engine === chromium) {
          const [route] = Object.keys(fixture.manifest.routes);
          for (const variant of ['bad-abi', 'disabled']) await exercise(browser, fixture, route, variant, profile);
        }
      }
    } finally {
      await browser.close();
    }
  }
} finally {
  server?.close();
}
