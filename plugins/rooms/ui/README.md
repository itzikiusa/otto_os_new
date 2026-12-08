# Rooms UI

Build with `npm ci`, `npm test`, and `npm run build`. The build writes a digest-addressed manifest and ES modules under `dist/`. To verify against the frozen Otto source, set `OTTO_UI_SOURCE` to the frozen checkout's `ui` directory when running `npm test`. Use `npm run refresh -- <otto-ui>` to refresh the snapshot deliberately.

The `rooms` route uses Otto's Rooms route selector for the lobby, inline rooms, and recap archives. `room` and `room-host` take the existing `roomId` prop and render the guest and host windows. The shell still owns their pre-auth or authenticated mounting and native window policies. `startRoom` is available to Agents and Threads.

The host supplies the shared room credential cache and tab/window handoff along with the design system, transcript renderers, and session state. It also serves the existing same-origin `/room-recap-worklet.js` public asset for audio capture. `source-snapshot.json` covers the package source and expected host modules. Live-room, native-window, and capture acceptance require Otto host integration.
