# Containers UI

The `containers` entry uses Otto's current Containers page, runtime and context state, resource tabs, container details, logs, statistics, terminal and run modal. Otto supplies the shared stores, confirmation, terminal session and design components.

Run `npm ci`, `npm test`, and `npm run build`. Set `OTTO_UI_SOURCE` to the frozen Otto `ui` directory to compare compiled assets and source digests. Run `npm run refresh -- <otto-ui>` to refresh the snapshot deliberately.

The Go migration seam is the Docker Engine transport and resource model. Start with read-only inspect, stats, and multiplexed log decoding against a temporary Unix socket fixture. Add log follow, build and pull streams with cancellation and backpressure, then model lifecycle writes as single attempts. Keep endpoint and context authorization, confirmations, secret reveal, runtime ownership, and terminal grants with the host until their respective cutovers.
