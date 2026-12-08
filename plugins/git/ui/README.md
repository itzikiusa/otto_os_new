# Git UI

This package builds Otto’s Git page from the existing Svelte source. It includes the repository landing page and tabs, Focus, history and the working-tree panel, pull requests and review, conflict resolution, worktree management, and recovery tools.

```sh
npm ci
npm test
npm run build
```

The build prints the path to a content-addressed `dist/` manifest. Keep the complete artifact directory together for its entry points, shared chunks, lazy chunks, and stylesheet. The manifest records SHA-256 checksums for every artifact, the exact inputs from Otto, and the dependencies the host must resolve.

| Host route or surface | Entry | Export |
| --- | --- | --- |
| `#/git` and its repository, PR, graph, Focus and review paths | `git.mjs` | `default` |
| Shell right panel | `git-panel.mjs` | `default` |
| `#/settings/git-accounts` | `git-accounts.mjs` | `default` |
| Threads pull-request sheet | `create-pr.mjs` | `default` |
| Threads commit sheet | `commit-card.mjs` | `default` |
| Threads push flow | `git-push.mjs` | `runPush` |

The loader must use Otto’s existing router, Git store, event handlers, workspace and permissions state, API client, shared diff cache, and Svelte runtime. Load the manifest’s stylesheet before mounting components. Resolve the `@otto/host/lib/<path>` specifiers to the same module instances as the host. Git also imports two host feature modules, `@otto/host/modules/agents/JiraIssuePicker.svelte` and `@otto/host/modules/settings/sections.ts`. The manifest lists these imports individually and records compatibility hashes for the host modules and shared theme styles.

The captured source files all live under `src/modules/git`. The refresh follows runtime imports, including lazy panels. Older Git-local `diff-load.ts` and `toolbarFit.ts` have no runtime consumers in this snapshot. Git and IDE use the same `lib/diff/diff-load.ts` from the host.

To refresh and verify against an Otto UI source tree:

```sh
npm run refresh -- /path/to/otto/ui
OTTO_UI_SOURCE=/path/to/otto/ui npm test
```

Refresh records the source commit and the working-tree contents by file hash. It checks for existing local edits before replacing captured files. The source comparison test requires the standalone build and the source-tree build to produce identical manifests and artifacts.
