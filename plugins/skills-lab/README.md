# Otto Skills Lab static reviewer

This repository contains the deterministic Go reviewer for a staged skill package. `internal/skillstatic.Review(dir)` returns the existing Skills Lab report with its verdict, scorecard and ordered findings. It reads skill files and checks cited-path existence. Its fixtures use temporary directories and bundled sample packages.

```sh
go test ./...
go vet ./...
go build -trimpath ./cmd/otto-plugin-skills-lab
```

The Go source comes from `internal/skillstatic` at Otto Go revision `6ebb7b5ec09c367888fd0570547d8cf74861f889`. That port used Rust revision `1f2ef5417569cd885d4768c34f10deca770c4b6d`. The [source ledger](internal/skillstatic/source-cases.json) records 14 Rust test groups and 27 assertion expressions, with a Go test and fixture hashes for reproducibility. The local dependencies keep the strict Serde-compatible JSON value reader, source UTF-8 replacement, Unix path handling and pinned Unicode case conversion from the Go port. The module targets Go 1.27 and retains the pinned `golang.org/x/text` release.

The `otto-plugin-skills-lab` worker speaks Otto’s private protocol v1 over stdin and stdout. Each request is one JSON line with `version: 1` and `input: { path }`. The path is an absolute directory staged by the host. A response carries `version: 1` and either the existing report in `output` or an `error`. Frames have a 16 MiB limit. Otto’s host is responsible for authorization, workspace membership, persistence, agent runs and event publishing.

When Otto Diagnostics includes sampled `telemetry.traceparent` in a request, the worker returns `telemetry.duration_ns` and `telemetry.outcome`. Otto can use the result to publish local spans, logs and metric points. The worker packages the same standard-library source as the catalog’s `workertelemetry` SDK.

The [Skills Lab UI package](ui/README.md) builds the existing page and its three tabs from the frozen Otto source.

## Library file inventory

The same worker can list the complete file tree for an existing library skill. The host keeps the public `/api/v1/library/skills/{name}/files` permission and existence checks. It supplies a canonical directory inside the configured library, and the worker opens only that root. The returned rows retain the native sort order, relative slash-separated paths, byte sizes, and binary flag from the first 512 bytes. Symlink entries are skipped.

This preview uses `OTTO_ENABLE_SKILLS_LAB_INVENTORY=1` in the daemon with a worker whose `--file-inventory-protocol` returns `1`. The v1 JSON-line operation has `input: { operation: "file_inventory", path }`. Static-review requests continue sending `input: { path }`. Without the preview flag or on worker failure, the host uses its original inventory implementation.

| Skills Lab operation | Runtime |
| --- | --- |
| Staged deterministic review and findings | Go worker with native fallback. The daemon stages targets, checks roles, and persists reports and progress. |
| Library package file tree | Go worker in the explicit inventory preview, with native authorization and fallback. |
| Library create, edit, conflict detection, deletion, ZIP publication, and provider-managed copies | Native library. A standalone Go ZIP staging candidate is available. |
| Provider review, summarization, fixes, retry, and cancellation | Native session lifecycle. |
| Evaluator matrix detail grid | Go projection available for an explicit host preview. The host authorizes, reads saved rows, and persists terminal states. |
| Golden tasks, matrix starts and cancels, evaluation runs, evidence, scoring, and promotion | Native platform, with existing saved records and authorization. |

The catalog’s `verification/skills_lab_proof.py` compares exact review reports, persisted SQLite rows, package inventory, and permission decisions on isolated data. It requires successful worker replies in a separate attribution run. Use `--expect-inventory-worker` only with a compatible preview daemon and worker.

## Shared-worker preview

`OTTO_ENABLE_SKILLS_LAB_OVERLAP=1` opts a compatible daemon into the shared driver. Keep the separate inventory preview flag enabled to use both operations. The daemon probes the verified executable with `--skills-lab-driver-protocol`, which returns `1`, then starts `--skills-lab-driver` using the existing request-ID worker transport. It permits one static review and one inventory at a time through one process. A second call of either operation can use the existing native fallback.

The driver's v1 requests contain `id`, `operation`, and the authorized `path`. It echoes the ID, accepts `cancel` for that ID, and emits the existing bounded telemetry fields. The catalog fixture's `--expect-overlap` option checks that each of 20 concurrent review and inventory pairs received two successful worker replies and preserved the saved review.

## Streamed file-open preview

`OTTO_ENABLE_SKILLS_LAB_FILE_READ=1` opts a compatible daemon into streamed reads for `GET /library/skills/{name}/file?path=…`. The daemon retains its caller permissions and resolves the file within the authorized library skill before dispatch. The worker reads one file descriptor, hashes the full file, retains its first 2 MiB for the existing lossy UTF-8 preview, and uses the existing first-8,000-byte binary check. The response keeps the original query path. Native fallback preserves the existing behavior for paths outside the worker’s canonical scope.

The v1 unary `file_read` request carries the authorized `path`, its canonical `relative_path`, and the original `requested_path`. Its bounded JSON response is forwarded by the host after schema checks. The preview worker advertises this operation with `--file-read-protocol`. The native writer still enforces the same `if_hash` precondition. The catalog’s `verification/skills_file_read_proof.py` checks payloads, aliases, permissions, source attribution, and stale-write conflicts across seeded sizes.

## Evaluator matrix detail preview

A compatible host can opt in with `OTTO_ENABLE_SKILLS_LAB_MATRIX=1`. The worker accepts the v1 operation `matrix_project` with the host's `input.matrix` snapshot. It returns ordered `cells` and a proposed `terminal_status` for the existing detail route. The input contains grid dimensions, saved statuses and scores, and the applicable typed proof statuses. The host must check workspace membership before dispatch and stays responsible for database access and writes. `--matrix-protocol` returns `1` on a worker that supports the operation.

## Library ZIP staging candidate

`--zip-import-protocol` returns `1`. The unary `zip_import` input contains `path`, `archive_sha256`, and optional `name_override`. The daemon supplies the absolute path to a new private `0700` directory with a regular `archive.zip` and empty `package/`. The worker verifies the upload digest, stages portable Store/Deflate members inside `package/`, and returns `name`, `archive_sha256`, `files`, and `expanded_bytes`. The operation accepts up to 2 MiB compressed and caps actual expansion at 16 MiB. Archive formats that require native compatibility handling return a bounded error.

The host must discard the entire stage after an unsuccessful exchange. It remains responsible for authorization, same-filesystem publication, rollback, Library cache eviction, provider copies, and the HTTP response. The Go candidate currently has no linked host route.
