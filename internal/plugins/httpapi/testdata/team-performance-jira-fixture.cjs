// Root-only adapter around the unchanged source's actual private Jira fixture.
// No application endpoint is replaced; the plugin still calls the Go SQLHost.
'use strict';
const fs = require('node:fs');
const http = require('node:http');
const { startMockJira } = require(process.env.OTTO_PLUGIN_JIRA_FIXTURE_MODULE);
(async () => {
  const jira = await startMockJira();
  const control = http.createServer(async (req, res) => {
    let text = ''; for await (const chunk of req) text += chunk;
    let body = {}; try { body = text ? JSON.parse(text) : {}; } catch { res.writeHead(400); res.end(); return; }
    if (req.url === '/touch' && req.method === 'POST') jira.touch(body.key, body.at);
    else if (req.url === '/delay' && req.method === 'POST') jira.delayMs = body.ms;
    else if (req.url === '/fail-once' && req.method === 'POST') jira.failOnce(body.key);
    else if (req.url !== '/hits' || req.method !== 'GET') { res.writeHead(404); res.end(); return; }
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ ...jira.hits, issue: Object.fromEntries(jira.hits.issue) }));
  });
  await new Promise(resolve => control.listen(0, '127.0.0.1', resolve));
  fs.writeFileSync(process.env.OTTO_PLUGIN_JIRA_FIXTURE_READY,
    JSON.stringify({ jira_port: jira.port, control_port: control.address().port }), { mode: 0o600 });
  async function stop() { control.close(); await jira.close(); process.exit(0); }
  process.on('SIGTERM', stop); process.on('SIGINT', stop);
})().catch(() => { process.exitCode = 1; });
