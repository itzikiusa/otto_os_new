# MCP Control Plane UI

The `mcp` entry provides Otto’s existing `#/mcp` routes. It includes Overview, Tools, Profiles, External servers, Approvals, Audit, Activity, and the server rules view. The host retains the legacy `#/settings/mcp-servers` redirect to `#/mcp/servers`.

The UI uses the host's API client, workspace and authentication stores, resource access decisions, MCP profiles, and WebSocket event feed. The approval views share `mcp_approval_changed` with other surfaces and use the existing fallback polling when the feed is unavailable. The host and daemon continue to enforce the existing workspace and per-server grants. The package imports the shared Home link and shell triage model. Those and the other exact imports are recorded in the artifact manifest, along with the stylesheet that the host loads before mounting.

```sh
npm ci
npm test
npm run build
```

Refresh with `npm run refresh -- /path/to/otto/ui`. Compare the frozen Otto source to the independent build with `OTTO_UI_SOURCE=/path/to/otto/ui npm test`.
