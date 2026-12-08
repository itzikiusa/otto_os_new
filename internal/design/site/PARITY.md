# Site Studio render and publication slice

Read-only source: `crates/otto-design/src/site/{schema,theme,render,export,zip,http}.rs`, pin `1f2ef5417569cd885d4768c34f10deca770c4b6d`. The original stylesheet remains byte-preserved in `assets/site.css`; `export.go` embeds and consumes it in real standalone archive and preview output. Existing UI stylesheet assertions have not been edited by this owner.

## Implemented behavior

- Full source typed document/settings/page/section/style/responsive/child models, known-field defaults, ordered arbitrary props and strict source Value/schema parsing after the actual `designhall.ValidateSite` validator. All 27 section families and 11 item roles have real renderer branches; authored text/URLs pass the source escaping and per-media URL rules. Documents retain language/title/description, page navigation, CSS motion/responsive/tone/spacing and poster or source card fallback. No emitted scripts/editor hooks.
- Theme v1 uses the neutral actual `design/brand.BrandModel`; legacy token walking, traversal bounds, source slots/defaults/contrast/color parsing, background tone and CSS declarations remain concrete. There is no private substitute brand projection.
- `SiteCSS`, `StaticFiles` and `PreviewHTML` use the real theme and renderer. Static output is ordered pages, shared stylesheet, deduplicated resolved asset files and pretty `otto-publish.json`; duplicate legacy page output is rejected. Budget includes both ZIP headers and filename copies. Literal Unicode separators and escaped backslash text retain source serialization semantics.
- Actual stored ZIP writer sets UTF-8 flag, CRC-32, local/central/EOCD fields and version-time DOS stamp. The source sanity reader is provided for tests; it is not exposed as an arbitrary archive import validator. No ZIP64 or compression is invented.
- The HTTP resolver borrows the actual `designhall.Service`/Store/BlobStore. Brand precedence is project kit, document brand, then first unbroken artifact `uses_tokens` link. Reference selection retains approved/head/latest/sequence policy, workspace visibility, missing-reference redaction, immutable publish pins, title capture and poster presence **and absence**. Valid JSON `null` brand bytes remain readable rather than being mistaken for failed decoding.
- Source limits are unchanged: 60 rendered references, 25 MiB per asset, 150 MiB aggregate/archive, 12 MiB preview inline budget. File-mode reservations occur from blob metadata before each read. Local publication records pins and preview URLs; it does not write an arbitrary filesystem export path or upload outward.
- Export holds the actual shared blob reference guard through resolving and inserting the publish row. Real thumbnail replacement/GC is exercised: published old posters survive, a publication that captured no poster never acquires a later one. Source typed-document export/preview revalidation is retained, including omitted raw version becoming invalid typed version 0.

## HTTP composition API

`New(Options{Service: actualSharedService, Resolve: actualAuthentication, Policy: actualSharedDesignPolicy}) (*Handler,error)` requires the exact same profile store in the service and concrete `designhallhttp.Policy`. `Handles` and `ServeHTTP` cover only:

| Template (under `/api/v1`) | Explicit method | Workspace minimum |
| --- | --- | --- |
| `/design/artifacts/{id}/export` | POST | Editor |
| `/design/artifacts/{id}/preview` | GET | Viewer |
| `/design/artifacts/{id}/preview/{page}` | GET | Viewer |
| `/design/artifacts/{id}/publishes` | GET | Viewer |

GET also has source HEAD fallback. The central Design policy intentionally asks Design Edit for HEAD while retaining Viewer workspace access, just like the existing source policy; this inherited behavior has not been hardened or weakened. Same MCP/share/managed read-only/original-credential guard applies through exported delegates on the existing policy. Authentication and central admission precede path/body/query extraction; method mismatch precedes leaf authentication. Source known query duplicates fail; lossy form decoding preserves semicolons/malformed percent sequences. The shared source JSON extractor retains media/body/type/duplicate/unknown-field behavior.

Export responses retain ZIP headers, pinned version/sequence/publish IDs, local publication JSON, page URLs, array shapes and no-store/nosniff. Preview uses the exact source sandbox CSP and inline CSS/data assets. Publishes require actual artifact and workspace access and deliberately accept non-site artifact IDs as the source does. The handler owns no goroutines, process, network client or borrowed store; the daemon remains responsible for request admission/cancellation/Close joining around it. No daemon mount has been added by this owner.

## Evidence and limits

Tests were written first. Initial missing-API REDs were observed for BrandModel, schema, theme, renderer, pure export/ZIP and real HTTP/resolver. Additional observed semantic REDs corrected manifest Unicode serialization, typed-default revalidation and readable JSON-null brand handling. No original Rust tests/assertions were edited. Renderer sanitizer fixtures use typed direct deserialization exactly as source tests do; the intentional unsafe URL is not prematurely blocked by the production format validator in the fixture.

Observed bounded private race checks:

- Full `design/brand` + `design/site`: 1.139 s / 1.269 s after pure renderer/archive implementation.
- Full `design/brand` + `design/site` + unchanged base `designhallhttp`: 1.148 s / 3.579 s / 9.020 s after actual HTTP and semantic corrections.
- Final expanded full Site race: 3.114 s, including real thumbnail GC, original malformed-site save via actual base HTTP, strict request/query/HEAD controls and old pin decoding.
- Final shared Brand helper race: 1.272 s.

All commands used `GOMAXPROCS=2 dev/go test -p 2 -race`, private temporary SQLite/filesystem and actual auth/roles/grants. No native CLI, Git child, engine, external agent/network, user profile, cloud write or source mutation occurred.

`testdata/source.json` contains **25 authored source-case links / 146 source assert-macro sites** across the six Site files; `../brand/testdata/source.json` has the separate four model/helper links / 46 sites. Some Go tests combine source cases. These are case-level provenance with source/test hashes, not an independent proof that each assertion expression or every generated HTML byte has been differentially compared. Validators/extraction are reused from earlier `designhall` provenance and not double-counted here. Independent review and actual application mounting are separate coordinator gates. Full screenshot/UI behavior, a complete Rust/Go markup differential corpus, host lifetime tests and scale are not certified by these leaf results.

Remaining Design family scope is explicit: no Site import endpoint exists in source; the legacy admin import feature, Brand Kit export family, Design Assist/variants/learning and any automatic retention scheduler remain separately owned/pending. No outward publish target or placeholder endpoint was added.

## Independent Site review corrections

The independent reviewer reproduced three additional source gaps with immutable private overlays: missing representation Content-Length on HEAD preview/JSON/error responses; accepting Go-only hex/underscore float syntax in RGB components; and dropping materialized float64 props/legacy numeric tokens. Author combined replay first reproduced all three (race RED0.518 s), then narrow corrections set source response length before HEAD suppression, reused `rustfloat.Parse`, and serialized actual float64 values with `serdejson.MarshalFloat64`. Permanent assertion copies live in `review_regressions_test.go` with function names changed only to avoid duplicate overlay declarations. No original source assertions or independent fixture predicates were weakened.

Owner full race passed brand1.241 s / Site4.059 s / base DesignHTTP9.279 s. The reviewer independently reran all three original unchanged overlays plus full Brand/Site: PASS1.243 s /4.599 s, `/tmp/otto-site-independent-final.log`. These three findings are CLOSED within their tested scope. The independent report is `docs/reviews/site-studio-review.md`; neither that result nor these corrections certify every markup byte or turn the authored case-count map into an assertion-expression audit. Application mounting remains separately coordinator-owned.
