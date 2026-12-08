# Otto Insights plugin

The Insights UI packages Reports, Health, and report details at `#/insights`, `#/insights/health`, and `#/insights/r/<kind>/<start>/<end>`. Report popouts and action handoffs keep their existing routes. Schedule settings stay at `#/settings/insights` in the host.

The host provides its router, workspace and permission state, report and health APIs, event stream, and shared design components.

```sh
cd ui
npm ci
npm test
npm run build
```

Refresh the captured Svelte sources from an Otto UI tree with `npm run refresh -- /path/to/otto/ui`. Set `OTTO_UI_SOURCE=/path/to/otto/ui` when running `npm test` to compare the standalone artifact with a build from that tree. The content-addressed manifest records the source and allowed host imports.

## Go calendar

`internal/calendar` carries Otto’s report-period rules from the Go rewrite at `6ebb7b5ec09c367888fd0570547d8cf74861f889`. It takes the host-local calendar date to match the collector and current Rust implementation, including when UTC and local dates differ. Run `go test ./...` from this repository root.

The packaged UI continues to use the host’s report scheduler, storage and API.

## Go report archive

The worker serves the normal `/api/v1/insights/reports` and `/api/v1/insights/report-status` reads for an opted-in host. Otto authorizes the caller and supplies its own Insights directory. The worker reconciles daily, weekly, and monthly artifact filenames, hydrates the requested page, bounds summary previews, and checks publication state against the completion manifest and `index.json`. It reads files beneath the authorized archive directory. The host continues to serve authorized report artifacts and manages provider execution, schedules, and action handoffs.

| View or action | Runtime |
| --- | --- |
| Report listing, pagination, previews, and publication status | Go report archive with native fallback |
| Report detail and popout | Native authenticated serving for HTML, summary, metrics, and the index |
| Manual regeneration, run attach and stop, and opt-in schedules | Native provider session lifecycle and completion artifacts |
| Health and slow operations | Native diagnostics and telemetry APIs |
| Report action handoffs | Existing host navigation, workspace permissions, and action routes |

The private v1 JSON-line protocol takes `input.operation` as `reports` or `report_status` and requires an absolute host-provided `input.dir`. `reports` accepts `offset`, `limit`, `latest`, and `summaries`. `report_status` accepts `key` and `summary`. The worker returns the same report DTOs. The optional standard worker telemetry reports only duration and outcome.

Run `go test -race ./...` and `go vet ./...`. The catalog’s `verification/insights_proof.py` uses a fresh HOME and synthetic artifacts to compare the public native routes with the Go worker, then checks installed routing, successful worker replies, and serialized latency when both `--catalog` and `--ui` are supplied.
