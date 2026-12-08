# Agents UI

Build with `npm ci`, `npm test`, and `npm run build`. The build writes a digest-addressed manifest and ES modules under `dist/`. To verify against the frozen Otto source, set `OTTO_UI_SOURCE` to the frozen checkout's `ui` directory when running `npm test`. Use `npm run refresh -- <otto-ui>` to refresh the snapshot deliberately.

The `agents` route keeps the inbox, split and tiled sessions, thread and database panes, and conversation file previews. The scoped `s` route takes the existing `sessionId` prop. The shell still mounts it before ordinary login and supplies its existing context menu and confirmation overlays. The named embeds cover session and conversation surfaces reused by other pages and the actions mounted by the shell.

The package uses host-owned workspace, split layout, routing, terminal, file opening, permissions, and design modules. `source-snapshot.json` covers the package source and expected host modules. Native windows and terminal/session acceptance require Otto host integration.
