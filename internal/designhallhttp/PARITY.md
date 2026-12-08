# Design Hall base HTTP adapter

Pinned source: `1f2ef5417569cd885d4768c34f10deca770c4b6d`, primarily `crates/otto-design/src/http.rs`, `types.rs`, actual `otto-server/src/design_hall.rs` and central `feature_guard.rs`/policy tables. Authoritative source contracts remain `docs/contracts/`; no source file was modified.

## Concrete composition and lifecycle

`New(Options{Service, Resolve, Policy, Validator})` requires the actual `*designhall.Service`, authenticated `auth.Context` resolver, concrete `*Policy` from `NewPolicy(service.Store().Pool(), managedWriteGuard)`, and a nonnil typed content validator. Mismatched state or typed-nil validators are refused. The host supplies `ProductionValidator{}`: actual complete source scene3d v1/v2 parsing, with remaining formats' real service validation. The original source HTTP fixture's stricter HTML rule is retained in a private validator that delegates every other format to ProductionValidator; it is not production's policy or an allow-all substitute.

The service is borrowed, as are its actual SQL pool and optional event bus. This handler starts no workers, performs no install/import/native export/agent action, and owns no Close lifecycle. The host must use an owned data directory, initialize actual FTS5 when compiled in, retain actual credential context in Resolve, and bind the required host guard to current managed-session metadata. No alternative store, fake file IO or generic callback publication is used. `Handles` matches the exact source base route shapes; `ServeHTTP` supports the `/api/v1` prefix.

## Registered concrete surface

All paths below are relative to `/api/v1`. Each GET also has source HEAD behavior; unsupported methods return405/Allow and unregistered family routes remain404.

| Path | Explicit methods | Actual service/DAO |
| --- | --- | --- |
| `/design/projects` | GET POST | visible workspace list; validated CreateProject |
| `/design/projects/{id}` | GET PATCH DELETE | actual row/role; canonical `project:` lock/reload/merge; archive or empty hard-delete |
| `/design/artifacts` | GET POST | exact filters/keyset/story projection; real CreateArtifact/decode/fork/story/author/host validation |
| `/design/artifacts/{id}` | GET PATCH DELETE | Detail/WithContent; real locked metadata/approval dependency; archive/hard-delete |
| `/design/artifacts/{id}/content` | GET PUT | raw head blob/cache; required content custom JSON/decode/host validation; real CAS publication |
| `/design/artifacts/{id}/thumbnail` | GET PUT | SHA cache/raw PNG/WebP sniff; real thumbnail reference/GC |
| `/design/artifacts/{id}/versions` | GET POST | real version list; named snapshot with actual working bytes/validator/CAS |
| `/design/artifacts/{id}/versions/{v}/content` | GET | real per-artifact version resolution; immutable cache |
| `/design/artifacts/{id}/versions/{v}/restore` | POST | real server-side immutable blob recommit/CAS/provenance |
| `/design/artifacts/{id}/approve` | POST | human gate; real locked approval/signals/consumer publication |
| `/design/artifacts/{id}/links` | GET POST | out/in/both actual rows; target Viewer check, graph gate and actual insert |
| `/design/artifacts/{id}/links/{link_id}` | DELETE | source row ownership; extracted-link refusal; actual delete/events |
| `/design/links` | GET | up to100 sorted/deduplicated IDs; missing/invisible inputs skipped; real grouped links |
| `/design/search` | GET | actual FTS5 or source title/tag LIKE fallback; real grouped reference counts/story IDs |
| `/design/signals` | GET POST | actual filters/since/workspace scope and signal validation/rows |
| `/design/admin/prune` | POST | actual protected-version plan/manual prune; no scheduler starts |
| `/design/admin/storage` | GET | actual storage/retention gauge |
| `/design/admin/auto-tidy` | PUT | actual root setting+storage result; no scheduler starts |

18 templates/29 explicit methods/13 implicit HEAD bindings are inventory counts, not independent certification.

## Source security and extraction order

Resolve actual credential → MCP-only ceiling → approval's human credential class → required current managed read-only host guard → share/OTP scope ceiling → actual global Design feature/grants → path/query/JSON extraction → actual workspace-role checks. Path params are percent-decoded only after route matching; invalid UTF-8 yields source400 after outer guard. The actual role checker retains source root and scratch behavior. List visibility uses real known workspace rows and role checks; requested workspace is checked first. Missing artifacts/projects are loaded before workspace permission checks. Cross-workspace link rows retain their source IDs, but other-end artifact summaries are filtered by Viewer access.

Two inherited permissions are deliberately preserved, per coordinator direction: central `/design/*` uses GET→View and every other method (including HEAD)→Edit; `/design/admin/*` requires Design:Admin. Admin storage/whole prune/auto-tidy then use the raw `EffectiveUser.IsRoot`, not RootAuthority. A writable managed root credential can therefore reach these inherited root operations; readonly is still refused by the actual host guard, and approval still requires a human. No unsolicited security correction or fabricated root grant was introduced.

Standard JSON extraction uses the shared ordered case/duplicate-sensitive typed Serde schema, including nested positional request structs, typed arrays, unknown IgnoredAny and422-vs400 errors. Standard media failure is415. Create/content/named body cap40MiB; metadata PATCH4MiB; raw thumbnail2MiB+64KiB; other JSON2MiB. Source PUT content deliberately buffers first, then checks artifact Editor permission, then its custom media/typed decode; malformed/typed content body errors are core Invalid400 (`invalid JSON body: ...`) rather than standard422. Semantic byte caps and media sniffing remain in the actual service.

Query parsing retains source form semantics: semicolons ordinary, plus-to-space, lossy UTF-8, literal malformed percent, known duplicates and first encountered typed error. Known field types and source error paths are preserved; unknown fields/duplicates stay ignored. Exact i64 signs/overflow, bool values, timestamp normalization, cursor and status validation are covered. HTTP error/JSON output is buffered without an extra newline and retains HEAD Content-Length. Body suppression wraps before auth/errors and exposes Unwrap.

Source cache semantics are preserved: head/thumbnail private revalidation, version/SHA-keyed thumbnail immutable cache; repeated weak prefixes/comma lists/wildcards; the complete header must satisfy http::HeaderValue::to_str visible ASCII+HTAB. A304 occurs before blob IO; failed reads carry no successful cache headers. Raw content has nosniff+sandbox CSP, version/seq, byte length and artifact MIME. Source missing blob is404; an extracted-link delete is409.

## Tests and evidence

Tests first observed missing Handler/Options/NewPolicy/ProductionValidator APIs. Actual private SQLite/PAT/editor/viewer/admin/root fixtures exercise the service rather than an HTTP fake. Additional real session/share/MCP token tests preserve original credential ceilings, source managed-root behavior and readonly writes. Controls cover concurrent project merge, stale content/restore, actual hashes/working copies, immutable versions, extracted/cycle/bulk links, cross-workspace summary privacy, signals, cursor/story rows, renderer thumbnail sniff/caps/timestamp/GC, root settings, precise JSON/query/path/cache/HEAD behavior and actual scene3d rejection.

The source roundtrip's content-body search explicitly requires `EnsureFTS` in Rust; its unchanged body-search assertion lives in `source_fts_test.go` with `sqlite_fts5`. Portable tests separately exercise title/tag fallback. This is a real build capability distinction, not a fallback exporter or successful fake FTS.

The original4MiB/1ms-ticker/20ms-lag/up-to-three OS-preemption-attempt case is retained. Rust configures one async worker **and four separate blocking workers**. The approved Go equivalent uses two Ps for one active body job and the independent ticker; production GOMAXPROCS is never mutated. The initial stronger one-P stress was recorded as diagnostic, not a source-equivalent claim: race best46.8ms; normal21.33ms, profile replay81.89ms. The actual phase evidence test retains the one-P diagnostic without pretending it is the original source budget. Cooperative64KiB shared string scan yields preserve all bytes/strict UTF-8/escape/column behavior; long-string semantics were tested before and after the change. Equivalent normal scheduling passed0.541s with0.132ms worst lag and47.1ms request. Full shared-parser+HTTP race passed1.259s/6.653s before the final ETag ASCII regression/fix.

`testdata/source.json` preserves all11 original base HTTP case bodies by hash and95 direct original assertion macro sites with authored Go case links. Looped macro sites are not runtime assertion counts. This is author provenance pending independent expression-level review; it is not proof that every source assertion, full Design family, application mount, native export, APFS scale or scheduler lifecycle is certified. The final combined gate is recorded below once observed.

## Remaining scope

No daemon/application mounting was performed here. Source admin import and brand/site/render/export/publish/assist/variants/learning routes remain unregistered until their real dependencies exist. Retention remains explicit/manual; no autoscheduler/import startup is activated. Existing ordinary OS-error formatting/create_dir_all edges and extreme chrono-duration behavior remain noted in designhall/PARITY.md. No native renderer, real profile, provider, external URL, user credential or remote system was accessed.

Final observed checkpoint: `GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/serdejson ./internal/designhall ./internal/designhallhttp -count=1 -timeout 55s` passed serdejson1.362s/designhall16.605s/designhallhttp7.770s. This includes the strengthened actual invisible bulk row, exact source out-direction result, thumbnail SHA, default auto-tidy failure preservation, restore kind/provenance/blob reuse, visible-ASCII ETag and equivalent2P20ms scheduling assertions. Production files were frozen after the ETag fix. No original source assertion was edited or removed. A preceding combined attempt was blocked by a sibling settings compile error, subsequently fixed and independently gated by its owner; it is not represented as a Design runtime failure or pass.

Subsequent independent optional-SQLite-projection correction in the borrowed Design Store passed full designhall18.888s/designhallhttp8.216s. See designhall/PARITY.md for the exact typed-fallback scope and unchanged mandatory decoding. The new daemon/design_hall.go helper also passed its focused actual Store/Bus/PAT/session/marker/body-cancel/Close suite2.993s; it starts no background task and borrows service dependencies. The actual application mount regression first observed404vs401; mounting remains root-owned and is not claimed by the leaf or helper gate.

Independent optional-enrichment closure: the unchanged reviewer overlay passed1.545s and selected actual HTTP/source-policy tests passed2.259s. The concrete projection finding is closed. Independent helper replay encountered only a sibling staged workflow-test compile error, while the earlier actual helper runtime gate remains2.993s. Root owns the application mount and integrated replay after the shared compile checkpoint.
