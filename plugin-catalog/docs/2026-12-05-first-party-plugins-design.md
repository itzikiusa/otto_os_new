# Otto first-party plugins

Otto’s sidebar pages move to independently built and released plugins. A plugin owns the complete page, its feature runtime, and the feature tests. Its Go service and compiled UI are delivered together. Otto keeps the shell and canonical routes, workspace and account authorization, platform secret references, shared design system, desktop integration, and MCP governance. Settings and initial setup remain available before a plugin can be installed.

The first wave is Connectors, Git, and IDE. The same architecture covers Home, Agents, Threads, Rooms, Workflows, Personal Agents and Scheduled Tasks, Vault, Product and Design Hall, Skills Lab, API, Browser, MCP Control Plane, AWS, Kubernetes, Containers, CI, Insights, and Usage. Agents and the existing Product and Design Arena workflows remain available. Legacy application code and user data require parity evidence and owner approval before removal.

## Complete Connectors migration

One Connectors release owns the inventory, setup, imports and exports, native terminal and SFTP, both workbench and standalone Kafka routes, and MySQL, PostgreSQL, Redis, MongoDB, and ClickHouse workbenches. Keep `#/connections`, `#/database/<id>`, and `#/brokers/<id>`, resource grants, and the shared database components embedded in Agents and IDE. Read the current working-tree design as well as the tracked baseline.

The test matrix includes saved and ad hoc connection tests, RBAC and native DB credentials, TLS and SSH jumps and shared forwards, SFTP no-replace publication and transfer limits, database sessions and cancellation, completion, import and streamed export, reviewable writes, dashboards, history, saved queries, DB Watch, and workflow and MCP callers. Kafka covers topics, clients and partitions, schema registry, consume and produce, streamed and paged operations, and progressive consumer-group lag. Older Go code is a donor. The current Rust implementation and the active UI define parity.

Git then owns status, history, refs, stash, index, worktrees, conflicts, forge PRs and reviews, and watcher behavior. IDE owns the editor and all existing language modes, toolchains, LSP and debugger adapters, running and testing, previews, notebooks, collaboration, local and SSH files, and extension contributions. Include the Claude handoff for current-source verification of Java HotSwap, CodeLens, ESLint diagnostics, and SSH terminal metadata. These items need evidence independently of the port.

## UI and host interface

Build the current Svelte page and its cross-page contributions in the plugin repository. Reuse Otto's shared controls and singleton state through a versioned host bridge. The shell owns route history, workspace and auth state, global shortcuts, overlay placement, popouts, phone gates, theme, and cross-plugin launches. The runtime validates the artifact and host ABI before loading through an authorized native-webview and phone origin. Validate the packaged application as well as the development browser.

The app supplies one prebuilt instance of the shared UI and theme. A plugin uses those controls and tokens and keeps local layout and presentation in its own stylesheet. Compatible theme and shared CSS updates take effect in the installed page when the host is updated. Verify this using an installed release whose selector, manifest and assets stay byte-identical. An incompatible public design contract requires a new SDK version.

Keep old public REST, WebSocket, UI command and MCP entry points behind the same permissions. Read-only fixture comparisons can mirror inputs to both implementations. Streaming stateful operations have one owning plugin process, bounded concurrency and backpressure, cancel and restart semantics, and scoped leases from the host. State and migrations stay compatible with the preceding build until ownership moves with a tested rollback. An uncertain mutation gets a receipt or a reconciled state, with one write attempt.

## Install and MCP

Every plugin has its own GitHub repository under the Otto catalog and a local source checkout under `~/otto-plugins/src`. Stable and RC are selectable independently for each plugin. Activation verifies the expected publisher, platform, protocol, and artifact digest, stages an immutable version, and switches to it only after readiness. Previous versions remain available for rollback. The opt-in CLI pilot authenticates through GitHub CLI and validates GitHub’s published asset digest. Native installer progress, compatible full UI packages and publisher signing are release dependencies.

Each plugin declares tool contributions. Otto resolves names and aliases in both the session and outward catalogs, applies the existing token, session profile, workspace, resource, and approval policy, and preserves stable names and schemas across updates. A built-in tool already covering the action keeps its public name and appears once. New tools need explicit policy and validated schemas. Notify compatible clients of a list change after activation, grant change, crash, disable, or rollback. Verify desktop UI commands separately from agent MCP.

## Verification and promotion

- Freeze the existing behavior and active visual design. Compare each feature and its cross-feature callers using the same fixture, including desktop, mobile Full and Light, keyboard and overflow, light and dark, and authorized and denied users.
- Check native window buttons and the sidebar toggle together on an actual macOS window. Verify the toggle can be seen, clicked and used from the keyboard with the sidebar expanded and collapsed. Recheck a narrow window and RTL. Verify important labels stay readable and controls remain reachable when content grows or wraps. Use mixed Hebrew and English labels, paths and numbers to check text order. Check focus, selected rows and highlighted values in light and dark, and retain screenshots and interaction results.
- Verify channel selection, fresh install, update, incompatible artifact, partial failure, crash and recovery, data preservation, and rollback before changing defaults.
- Run the complete independent plugin suite and Otto scoped gate. A parity test must establish that the plugin actually served the operation.
- Record fresh-target, warm no-op, and one-feature edit builds with matching toolchain, profile and job limits. Compare the host plus plugin build path and verify the host build omits the moved implementation. Measure first and warm requests, p95 and p99, concurrent load, and aggregate process CPU and RSS with the same data.
- Keep the compatibility build and obtain owner approval before removing any source, route compatibility, or data.
