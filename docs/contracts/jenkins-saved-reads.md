# Saved Jenkins reads

The installed CI console uses these endpoints under `/api/v1`. They retain the saved-controller and job-tree shapes defined by the Jenkins console API and consumed by the existing CI UI.

| Request | Required grant | Successful JSON |
|---|---|---|
| `GET /jenkins/controllers` | `ci:view` | An array of saved controllers sorted by name with SQLite's case-insensitive collation |
| `GET /jenkins/controllers/{id}` | `ci:view` | The saved controller |
| `GET /jenkins/controllers/{id}/jobs` | `ci:view` | An array of job nodes with `X-Jenkins-Next-Offset` when there is a next page |
| `GET /jenkins/controllers/{id}/jobs?paged=true` | `ci:view` | An object with `jobs` and optional `has_more` and `next_offset` |
| `GET /jenkins/controllers/{id}/status?summary=true` | `ci:view` | Queue, online agent and executor counts with empty inventories and `summary_only: true` |
| `GET /jenkins/controllers/{id}/status` | `ci:view` | Queue and agent inventories with totals and optional continuation flags |
| `GET /jenkins/controllers/{id}/queue/{item}` | `ci:view` | One waiting, cancelled, or assigned queue item with an optional `build_number` |
| `GET /jenkins/controllers/{id}/job?job=` | `ci:view` | Recent builds, parameter definitions, and Build permission from the saved controller |
| `GET /jenkins/controllers/{id}/job?job=&probe_only=true` | `ci:view` | Build permission probe with empty build and parameter arrays |
| `GET /jenkins/controllers/{id}/build?job=&number=&mode=stages` | `ci:view` | Stage timeline with optional `stages_error` |
| `GET /jenkins/controllers/{id}/build?job=&number=&mode=header&tests=counts` | `ci:view` | Build header, stages, and JUnit counts without failure details |
| `GET /jenkins/controllers/{id}/build?job=&number=&mode=live` | `ci:view` | Current build status and stages with `tests: null` |

Live polling uses the same build-view response type as the header. It populates `number`, `result`, `building`, `timestamp`, `duration_ms`, `estimated_duration_ms`, and `display_name`. It returns empty cause, parameter, change, and artifact lists, omits revision and branch, and sets `extras_loaded` to `false`. A running build normally has `building: true` and `result: null`. Completion retains the final Jenkins result and duration. Missing or failed stages return the existing empty timeline and a `stages_error` when available while preserving the status. A failed build-status read fails the request. The `tests` query does not request test data in live mode.

Live mode reads the seven status fields and the existing stage timeline concurrently. Status and stage projection use the selected CI worker. Builds without the live projection decline before the host loads saved credentials or sends an upstream request. Console and stage-log routes retain their own raw cursor and continuation semantics. The renderer requests further log data when a live view refreshes and reloads the full header when a build completes.

Controller fields are `id`, `name`, `url`, `username`, `has_token`, `environment`, `allow_private`, `created_at`, and `updated_at`. The existing `workspace_id`, `color`, and `created_by` fields appear when present. The metadata endpoints avoid reading secrets from the secret store. The API token and its reference are excluded from both response shapes. An absent controller returns 404. Persisted `jenkins` grants continue to authorize `ci` when no canonical grant exists.

The job tree accepts `folder` as a slash-separated Jenkins job path, `depth` with default two and bounds one through four, `offset` with default zero, and `limit` with default 500 and bounds one through 500. Each nested list is fetched with a sentinel for continuation. Folder segments preserve Jenkins' double encoding for multibranch job names. Job page projection uses the verified active CI worker.

Status requests fetch the queue and agent documents concurrently, using the count-only upstream fields for summary mode. Detail accepts independently optional `queue_limit` and `agent_limit`, each clamped to one through 500. The corresponding offset applies only when its limit is set. Totals count complete inventories, and `queue_has_more` and `agents_has_more` appear only for an explicitly paged inventory. Queue item IDs are unsigned integers. Jenkins' missing item response maps to Otto HTTP 404.

The job view asks Jenkins for its newest 30 builds, parameter definitions and HTML Build permission probe. The active CI worker handles build-list projection. The host suppresses password parameter defaults and retains an optional `can_build_error` when the probe fails independently. The stages view uses the installed Graph View or Stage View projection. The supported worker operations are qualified with synthetic input before reading credentials or contacting Jenkins. The Stage View capability is remembered per controller URL for ten minutes, and a 404 invalidates the cached choice.

The initial Build tab header joins the exact header tree, stage timeline, and JUnit count requests. It reports missing reports as `tests: null` and exposes optional stage or test errors while retaining the header. A failed test count records a continuation from suite offset zero. `tests=none` skips the count request. The host omits password parameters' values and masks sensitive parameter data before returning the header. Build header responses leave changes and artifacts empty with `extras_loaded: false`.

Default, live, tests and extras views, full JUnit details on the initial header, and the job-build-causes view return a typed 501 before credentials or network use in this release slice.

The daemon authenticates and checks the CI grant before looking up a saved controller or sending a request. The host resolves the controller's token from the secret store and sends preemptive Basic authentication over guarded direct HTTPS or explicitly enabled numeric loopback HTTP(S). Redirects stay within the controller origin. An upstream Jenkins 401 or 403 returns an Otto upstream error. Otto's authentication failures use their usual 401 or 403 responses. Controller location and credentials remain host-owned. The worker receives a bounded Jenkins response document and job tree parameters through private IPC.

This implementation covers the existing read routes listed above. Broader private controllers, proxy support, controller mutations, full build details and log flows, queue actions, deployment actions, editor intelligence, and MCP actions are tracked separately.
