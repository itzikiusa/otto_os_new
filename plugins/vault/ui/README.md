# Vault UI

The standalone package exports the exact Vault source captured from current Otto, including the editor and reading view, folder and search navigation, graph controls, daily notes, attachments, recovery and documentation agent panels.

```sh
npm ci
OTTO_UI_SOURCE=/path/to/frozen-otto/ui npm test
npm run build
```

The build prints its content-addressed manifest. Keep the complete artifact directory together with its style, dynamic imports, worker entries and worker chunks.

| Host consumer | Entry | Export |
| --- | --- | --- |
| Shell `#/vault` route | `vault.mjs` | `default` |
| Browser “Save to Vault” and IDE “Send to Vault” | `vault-store.mjs` | `vault` |

The loader resolves the host-owned imports in the manifest to Otto's live stores, Svelte runtime and UI libraries. The existing `@otto/host/modules/vault/vault.svelte.ts` facade resolves through the host store loader, so the page and both pane bridges share the installed store. Product promotions and the Browser and IDE write actions use the existing Vault REST client. Global search and UI commands use the host's shared `vaultPort` registered by the mounted Vault page.

Load the stylesheet before mounting the page. The Canvas graph worker and note-render worker live under `workers/`. The note worker packages the frozen Markdown/Highlight.js source and dependencies inside its own module graph because worker imports use a separate module loader from the page.

To refresh source and verify reproducibility against an updated frozen checkout:

```sh
npm run refresh -- /path/to/frozen-otto/ui
OTTO_UI_SOURCE=/path/to/frozen-otto/ui npm test
```

`source-snapshot.json` records the Otto revision, source and host interface hashes, and shared design inputs.
