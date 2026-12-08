# Otto Usage plugin

The Usage UI packages `#/usage`, `#/usage/report`, and the admin-only `#/usage/otto` view. Threads can open the same Usage page in a sheet and use the exported `limitsBreakdown` and `providerMeter` helpers for allowance meters.

The host provides usage and limits stores, the authenticated API, account permissions, and shared design components.

```sh
cd ui
npm ci
npm test
npm run build
```

Refresh the captured Svelte sources from an Otto UI tree with `npm run refresh -- /path/to/otto/ui`. Set `OTTO_UI_SOURCE=/path/to/otto/ui` when running `npm test` to compare the standalone artifact with a build from that tree. The content-addressed manifest records the source and allowed host imports.

## Go accounting worker

`internal/pricing` carries the dated estimation table from the Go rewrite at
`6ebb7b5ec09c367888fd0570547d8cf74861f889`, including the five-minute and one-hour
cache-write split. `internal/accounting` compares the host's daily usage rows
with the normalized ccusage totals by day and model.

```sh
go test ./...
go build ./cmd/otto-plugin-usage
```

The daemon can delegate token-based forecasts and the arithmetic in
`/usage/ccusage-check` to this worker when a verified Usage release is active.
It supplies model and token counts or normalized comparison rows over the private
worker protocol. The host owns authentication, usage storage and rollups,
transcript and quota collection, the opt-in ccusage subprocess, and fallback
computation.
