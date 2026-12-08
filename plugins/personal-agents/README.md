# Otto Personal Agents

The UI package contains the current Personal Agents and Scheduled Tasks pages,
with the shared Threads conversation host. The agent editor and watchdog
template marker are available to Kubernetes Monitor.

The Go cadence package computes the next, due and served occurrences for
interval, daily, weekly, cron and one-off schedules. It also validates schedule
edits. Build `./cmd/otto-plugin-personal-agents` for the catalog worker. The
verified package supplies schedule preview, admission timing and cursor
calculations over the version 1 stdin/stdout protocol. Otto's daemon owns
authentication, timers, schedule admission, task execution and run history.
Install this package with Threads to provide the shared conversation view and
session controls.

- Run `go test ./...` to replay 587 vectors recorded against Otto's Rust
  cadence source, including through the worker envelope. The receipt in
  `internal/cadence/testdata/` pins the source and output hashes.
- From `ui/`, run `npm ci --offline --ignore-scripts --no-audit` followed by
  `npm test` and `npm run build`. Set `OTTO_UI_SOURCE` to the frozen Otto
  `ui/` directory when testing source equivalence.

The bundled `internal/cadence/zoneinfo-2025b.zip` uses the public-domain IANA
2025b data in the pinned `chrono-tz` 0.10.4 crate. It was compiled with
`zic -b fat` from `africa`, `antarctica`, `asia`, `australasia`, `backward`,
`etcetera`, `europe`, `northamerica` and `southamerica`. The ZIP contains all
597 names, with aliases dereferenced and entries sorted by path. Its SHA-256
is `09f2674f064c5b0c9ee2e4349feca7ca26723cec899711f943f5a3e6d93dde14`.
