# Otto plugin UI packager

Bootstrap a standalone Svelte package from a frozen Otto UI snapshot. The generator tracks only source files reached by declared entry points. Each plugin repository keeps its own source, npm lock, and build scripts. Building an existing snapshot needs only that repository and its installed dependencies.

Create `ui/plugin.json` in the plugin repository. For example:

```json
{
  "plugin": "rooms",
  "owned": ["modules/rooms/", "shell/RoomsRoute.svelte"],
  "routes": { "rooms": "shell/RoomsRoute.svelte" },
  "embeds": {
    "guestRoom": { "source": "modules/rooms/RoomGuest.svelte", "export": "default", "file": "room-guest.mjs" }
  },
  "host": ["modules/threads/threadMenu.ts"]
}
```

- Each `routes` key is a canonical Otto route name. Entries expose the original Svelte `default` export. An `embeds` entry names a public host integration and the one export the build must verify. Other source exports are preserved as well.
- `owned` paths are relative to the Otto UI `src/` directory. A trailing slash identifies a directory. Entries otherwise name exact files. `host` uses the same path format to admit intentional cross-feature imports. Shared `lib/` imports are always admitted. `externalOwned` hands specific paths inside an owned directory back to the host when they hold state that must have one instance.
- `assets` accepts exact checkout-relative JSON files and files imported with `?raw`. The build rebases them into the standalone snapshot. An absolute public URL in app code remains a host asset.
- `workerOwned` accepts exact shared source files a Web Worker needs to bundle locally. Document import maps are unavailable to worker module loads. Install and lock worker-only npm dependencies in the plugin package. Browser-facing imports of the same shared code continue to resolve through the host.

```sh
node /path/to/catalog/ui-packager/bootstrap.mjs /path/to/plugin/ui
cd /path/to/plugin/ui
npm ci --offline --ignore-scripts --no-audit --no-fund
npm run refresh -- /path/to/design-current/ui
OTTO_UI_SOURCE=/path/to/design-current/ui npm test
npm run build
```

Set `OTTO_EMIT_UI_PROVENANCE=1` when building a package for the strict host bundle audit. The manifest includes a hash for `bundle-provenance.json`, which records the emitted JavaScript chunks and their source inputs. Existing JavaScript and CSS bytes stay the same.

Bootstrap refuses to overwrite a different file. On subsequent refreshes the package checks that existing source files still match the previous receipt or the new source, and preserves local edits by stopping on a conflict. Refresh leaves files that are no longer reached in place for review. The source comparison is optional for independent development. Set `OTTO_UI_SOURCE` when checking the snapshot against its frozen origin.

The build prints `dist/<sha256>/manifest.json`. Keep the manifest and all listed assets together. Schema 1 records `routes`, `embeds`, `styles`, runtime `hostModules`, `assets` with SHA-256 checksums, and `source` with the exact origin and compiled input receipt. The receipt includes host sources resolved before tree shaking. Package-peer imports retain their original IDs. All other externals use `@otto/host/<path under ui/src>` with the resolved suffix, for example `@otto/host/lib/router.svelte.ts`. The host must supply the same shared module instances and apply the artifact stylesheet before rendering components. A CSS package-peer import needs a host module whose load applies the stylesheet.

When the host checkout publishes `src/lib/design-sdk.json`, refresh records its
supported SDK version alongside the raw `app.css` and `lib/tokens.css` hashes.
The SDK version governs design compatibility; the hashes remain build
provenance. Older snapshots without an SDK declaration keep legacy exact-hash
validation. Existing snapshots retain their recorded SDK declaration until
refresh.
