# Otto Home plugin

The Home UI packages the `#/home` page, its Today inbox, local spaces, and all seven live widgets. The MCP approvals surface uses the `homeNeedsYouLink` contribution, which shares the same Today store as the page.

The host provides the sidebar and floating bar, authorization, workspace and session state, the UI command port, and the existing feature APIs. The Home widgets also share the Database Explorer `WidgetCard` and Kubernetes health and formatting helpers with the host. First-run setup belongs to the shell.

```sh
cd ui
npm ci
npm test
npm run build
```

Refresh the captured Svelte sources from an Otto UI tree with `npm run refresh -- /path/to/otto/ui`. Set `OTTO_UI_SOURCE=/path/to/otto/ui` when running `npm test` to compare the standalone artifact with a build from that tree. The content-addressed manifest records the source and allowed host imports.
