# CI UI

The `ci` entry uses Otto's current provider selector and Jenkins console, including controller setup, jobs, builds, stages, logs, queue, parameters, diagnosis, and artifact download. The shell continues to map legacy `jenkins` routes to `ci`. Jenkins transport and IDE replay remain on the existing host interfaces.

Run `npm ci`, `npm test`, and `npm run build`. Set `OTTO_UI_SOURCE` to the frozen Otto `ui` directory to compare compiled assets and source digests. Run `npm run refresh -- <otto-ui>` to refresh the snapshot deliberately.

The Go migration seam is Jenkins controller reads with progressive log offsets, bounded stage-log tails, and streamed artifacts. Compare these with current Otto through an isolated fake controller, including nested job names, redirects, cancellation, and controller switches. Build, abort, rebuild, and replay need a dedicated parity check for credentials, crumb handling, confirmation, IDE callers, and MCP policy.
