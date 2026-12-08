# Threads UI

The `threads` entry provides Otto’s existing `#/threads` and `#/threads/<id>` views. The owned source includes the structured runtime, legacy conversations, presets, and Thread Flows. Workflow conversations, Personal agents, IDE and the shell open the embedded runtime through the existing `lib/runtimeThreadPort` registration. Workflows and Thread Flows use separate routes and stores.

| Existing consumer | UI export |
| --- | --- |
| Threads page and deep links | `threads.mjs` |
| `#/settings/threads` | `threads-settings.mjs` |
| Shell runtime registrations | `runtime-thread-view.mjs`, `runtime-mention-menu.mjs`, `ide-runtime-bridge.mjs` |
| Agents inbox and conversation | `thread-details.mjs`, `thread-usage.mjs`, `runtime-menu.mjs`, `runtime-threads.mjs`, `thread-families.mjs`, `thread-inbox.mjs`, `thread-nav.mjs` |

Keep those consumers on the same module instances as the Threads page. The runtime and inbox stores own their subscriptions and consume the host's runtime event feed, MCP approval events and workspace access state. The host stays responsible for transport, permissions, routing, theme, and the Svelte runtime. The manifest includes the plugin's stylesheet, chunks, and exact host imports. Cross-feature imports cover the existing Agents conversation views, Git actions, Rooms components, Settings, Usage, and the shell's shared triage model. Corresponding plugin exports can resolve those paths as host integrations move.

```sh
npm ci
npm test
npm run build
```

Refresh with `npm run refresh -- /path/to/otto/ui`. Compare the frozen Otto source to the independent build with `OTTO_UI_SOURCE=/path/to/otto/ui npm test`.
