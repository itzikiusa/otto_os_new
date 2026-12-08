# Otto Product plugin

The UI package builds Product Stories, Design Hall, and Canvas from Otto’s frozen design source. The existing daemon continues to serve story and attachment operations, design versions and publishing, Canvas scenes, agent turns, and the existing MCP tools.

| Host surface | Entry | Export |
| --- | --- | --- |
| `#/product`, story and Learnings routes, and the legacy Design redirect | `product.mjs` | `default` |
| `#/design` and its Create, studio, and artifact routes | `design.mjs` | `default` |
| `#/canvas`, scene redirects, and the legacy Canvas editor | `canvas.mjs` | `default` |
| Session side-panel Canvas tab | `canvas-panel.mjs` | `default` |
| Session attach-story picker | `attach-product-story.mjs` | `default` |
| D2 diagrams in Agents, Vault, and IDE | `d2-renderer.mjs` | `renderD2` |

The host owns the router, workspace and grants, session references, event bus, Product and Canvas stores, the API client, and security checks. Resolve `@otto/host/lib/` imports to the host’s existing instances. Use the package manifest for exact imports, source hashes, stylesheets, and asset digests. The host must resolve the `@excalidraw/excalidraw/index.css` import to a JavaScript module that applies Excalidraw’s stylesheet. Serve Otto’s existing `assets/excalidraw/` fonts under the UI base URL. D2 and the Three.js loaders retain their package dependencies. Keep the story tab’s classic Arena fallback, the Hall mirror handoff, and the Canvas editor available for boards that cannot open in Design Hall.

```sh
cd ui
npm ci
npm test
npm run build
```

To refresh from the frozen Otto UI source, run `npm run refresh -- /path/to/otto/ui` from the same directory. Mounting the exported surfaces in the host requires the first-party UI loader and existing daemon contracts.

`go test ./...` exercises the standalone Design Hall contrast report for ordered brand color tokens. The calculation comes from the Go rewrite at `6ebb7b5ec09c`, under `internal/design/brand` and preserves the Rust impact report’s values, order, and warnings. The host continues to own brand-document parsing and impact-preview requests.

## Product transcript search worker

Build `./cmd/otto-plugin-product` with Go 1.27.4. A daemon with the Product worker integration can select the verified package through `OTTO_FIRST_PARTY_PLUGIN_DIR` and opt in with `OTTO_PRODUCT_GO_TRANSCRIPT_SEARCH=1`.

`GET /product/stories/{id}/transcripts/search` retains its existing request and response. The daemon checks Product View and the owning workspace before selecting saved rows. The Go worker receives a transcript’s title and body as one string, the host's lowercase literal query, and the remaining match budget. The host supplies Unicode text already lowercased using Rust’s contextual behavior. The worker applies ASCII lowercase to raw ASCII and counts non-overlapping matches. It returns only the count. The daemon owns SQL, DTOs, cursor order, caps, fallback, and authorization. [Product verification state](state.md)
