# Otto IDE UI

This package compiles Otto's current IDE workbench from the Svelte and TypeScript under `src/modules/ide/`. The source snapshot follows the two route entries and the shell's window title down through lazy panels. It contains the IDE-owned code reachable from those entries. Its build needs Node, npm dependencies, and the snapshot in this directory.

```sh
npm ci
npm test
npm run build
```

The build prints a content-addressed `dist/<digest>/manifest.json` path. The manifest records source and asset SHA-256 hashes, all entry exports, and the emitted external imports. Ship its complete directory together, including the lazy chunks and `ide-ui.css`.

| Existing Otto surface | Entry module | Export |
| --- | --- | --- |
| `#/ide`, `#/ide/security`, and IDE query links including Scratches and collaboration | `ide.mjs` | `default` |
| `#/workbench` redirects to `#/ide?scratches=1` | `workbench.mjs` | `default` |
| Shell window title for the open IDE project | `ide-window-title.mjs` | `ideWindowTitle` |

All three entries come from the same build so the page and shell can use the same window-title store. A loader must mount the page inside Otto's existing Svelte runtime, use the existing route table and collaboration boot path, and load the stylesheet with the shell's theme and global styles. `@otto/host/` imports refer to the exact paths under `ui/src/`. The host must resolve shared stores and components to the module instances it already uses. Bare package imports also use the host's package versions.

## Runtime dependencies

- Otto's shell and client libraries provide routing, workspace and user state, app chrome, preferences, keyboard commands, authorization, confirmation, and API transport.
- The shared CodeEditor and its CodeMirror language packs, language-server clients, diagnostics, and editor extensions are host modules. The IDE snapshot contains their existing consumers and language-specific IDE workbench features. Language servers, runtimes, toolchains, and debugger adapters still come from the host's IDE backend and local or SSH target.
- The same backend serves file I/O and watches, projects, local history, run and debug sessions, terminals, notebooks, collaboration, and DB Watch. This frontend build does not replace those services.
- SQL grids and confirmation use the shell's registered database bridge. SQL handoff uses the shared database handoff store. Thread and Agent panels use the shell's registered runtime and conversation ports. Send-to-Vault and D2 previews also require the named Vault and Canvas modules in the manifest.
- Desktop-only capabilities such as terminal popouts and native shortcuts still depend on the shell and its Tauri runtime. Artifact tests exercise build, source identity, and exports. They do not exercise desktop or phone navigation, authentication, language tooling, or native interactions.

## Refresh and compare

```sh
npm run refresh -- /path/to/otto/ui
OTTO_UI_SOURCE=/path/to/otto/ui npm test
```

Refresh uses the checkout's current source contents and records its Git revision, source-file hashes, host-module hashes, and the host lockfile and theme hashes. It refuses to overwrite locally modified snapshot sources. The optional comparison test compiles from both sources and requires identical manifests, module bytes, and stylesheet bytes.
