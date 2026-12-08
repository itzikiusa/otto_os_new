# Otto Browser plugin

The UI package builds the existing Browser page from Otto’s frozen design source. It includes Reader and Live views, annotations and agent handoff, tab and credential UI, simulator views, the classic take-over panel, and Browser settings.

| Host surface | Entry | Export |
| --- | --- | --- |
| `#/browser` and the Threads inspector | `browser.mjs` | `default` |
| Classic Browser side panel | `browser-panel-v1.mjs` | `default` |
| Shared Browser side panel | `browser-panel-v2.mjs` | `default` |
| `#/settings/browser` | `browser-settings.mjs` | `default` |

The host supplies the shared Browser stores, `browserPort` registration, account and workspace permissions, session target metadata, native webview and Tauri bridge, remote streams, and simulator APIs. Save to Vault loads the host’s existing Vault store. Resolve the shared Settings controls through the host and load the stylesheets in the package manifest before mounting the views. Register the exported `browser.mjs` component with `browserPort` for the Threads inspector, and preserve the host’s `active` prop when mounting the classic panel.

```sh
cd ui
npm ci
npm test
npm run build
```

To refresh from the frozen Otto UI source, run `npm run refresh -- /path/to/otto/ui` from the same directory. Existing host authorization, proxy and credential policy, and native/live browser ownership still apply.

`go test ./...` exercises the standalone Browser annotation, ask, and summary prompt builders. The prompt builders come from the Go rewrite at `6ebb7b5ec09c`, under `internal/browser`. The port includes the current host’s fenced live page text. The host supplies the fresh per-call nonce and continues to own authorization, session delivery, browser state, and page fetching.

Build the Browser worker with `go build ./cmd/otto-plugin-browser`. The private protocol serves tab title and title-fetch decisions and projects Chromium history controls and navigation targets for the host. History requests carry only entry counts, indices, and direction. Otto applies the results after access checks and owns the browser process, page fetches, URL policy, profiles, credentials, live control, and write approvals.
