# Otto worker telemetry

This standard-library Go package measures a single operation on Otto's private stdin and stdout channel to the worker. It targets Go 1.27. The worker reads the optional request metadata and reports only its monotonic operation duration and classified `ok` or `error` outcome. Absent or invalid metadata produces no measurement. It accepts W3C version `00` with lowercase, nonzero trace and parent IDs and sampled flags `01`.

```json
{"version":1,"input":{},"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}
{"version":1,"output":{},"telemetry":{"duration_ns":42000,"outcome":"ok"}}
```

Otto owns Diagnostics opt-in, context lineage, stable operation names, duration validation, and export of OpenTelemetry spans, logs and metrics to its managed local collector. This helper has no exporter, background tasks or endpoint. The measurement schema has no request fields, paths, queries, credentials, exception strings, attributes or trace IDs. Worker repositories can mirror `telemetry.go` byte-for-byte into their own `internal/workertelemetry/` directory for standalone builds.

```sh
go test -race ./...
```
