# API Client UI

| Existing surface | Entry |
| --- | --- |
| `#/api` and `#/api/<request-id>` | `api.mjs` |
| Shell right panel | `api-panel.mjs` |

Load the stylesheet from the manifest before mounting either default export. Use the same host modules for both so the page and panel share the existing draft, history, workspace, and routing state.

```sh
npm ci
npm test
npm run build
```

Refresh with `npm run refresh -- /path/to/otto/ui`. Verify against the source with `OTTO_UI_SOURCE=/path/to/otto/ui npm test`.

For an installed browser build, pass this package's `dist/<digest>/manifest.json` to the host as `OTTO_INSTALLED_API_UI_ABI_MANIFEST`. Use the matching Precision source for the host build. Install the package and start the isolated daemon with `OTTO_FIRST_PARTY_PLUGIN_DIR` and `OTTO_ENABLE_INSTALLED_PLUGIN_UI=1`. The page and Side panel use the same activated package and shared host store. [Installed browser verification](../state.md#installed-precision-browser)
