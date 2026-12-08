# Site Studio daemon composition

Read-only source pin: `1f2ef5417569cd885d4768c34f10deca770c4b6d`.
`otto-design/src/http.rs` merges `site::http::routes`, whose four bindings are
implemented by the existing `internal/design/site` leaf. Source contracts are
`docs/contracts/api.md`, Site Studio section. This helper closes the previously
unmounted Site subrouter, without constructing another Design service.

## Concrete host recipe

After the actual Design Hall runtime exists:

```go
sites, err := composeSites(ctx, store, tokens, policy, bus, designHall)
// Abort startup on error. Add sitesRoutes to the central authenticated route list.
handler = dispatchSites(handler, sites)
// During shutdown, before designHall/Bus/Store:
sites.Close()
```

The runtime's `.service` is the exact borrowed `designHall.service`, including its
actual BlobStore, derived indexes, publications DAO, reference lock and event bus.
The helper verifies selected Store/auth/grants/service/bus identity, a live Design
parent and an uncanceled owner context. It checks the validation-only migration
marker before handler construction. It never invokes a provider, scheduler,
renderer sidecar, engine, external network client or outward publication adapter.
There is no Start or recovery action to call.

| Source template under `/api/v1` | Method | Feature | Workspace |
| --- | --- | --- | --- |
| `/design/artifacts/{id}/export` | POST | Design Edit | Editor |
| `/design/artifacts/{id}/preview` | GET / HEAD | GET View; HEAD Edit | Viewer |
| `/design/artifacts/{id}/preview/{page}` | GET / HEAD | GET View; HEAD Edit | Viewer |
| `/design/artifacts/{id}/publishes` | GET / HEAD | GET View; HEAD Edit | Viewer |

`sitesRoutes` contains these four explicit bindings plus three HEAD fallbacks.
Dispatch uses the actual Site leaf Handles; it sends other methods on those
shapes to the leaf's 405 (before leaf authentication), retains strict trailing
slash handling, and delegates every unrelated route to the next handler. Base
Design Hall Handles deliberately does not match these templates. The concrete
existing Design policy preserves MCP restriction, credential class stamping,
managed read-only, share scope, feature grants and per-artifact workspace checks
in source order before the applicable path/body/query extraction boundaries.

## Source capability inventory (implemented leaf reused)

Site artifact create/save/approval/version/content belongs to the existing Design
Hall service and HTTP router. Site source schema/theme/render/export/ZIP modules
remain implemented in this leaf, with the same shared stylesheet and neutral
BrandModel. There are 27 section families and 11 child roles, navigation, source
link sanitization, brand selection and real stored reference resolution. Static
HTML and preview do not add scripts or a 3D runtime; embeds use pinned posters or
the source stand-in. Source renderer/validation limits and immutable pin handling
remain unchanged. All source limits and caveats are recorded in PARITY.md.

Export accepts only `local` and `zip`. Local creates an actual `design_publishes`
row and authenticated loopback preview URLs. ZIP creates actual static files,
manifest and archive bytes plus its publish row. Both pin the actual site,
brand, images and embeds while holding the shared blob reference guard. Preview
honors version/publish selection and source CSP/no-store/nosniff headers. History
uses the actual DAO and permits non-site artifacts as source does. Unsupported
outward targets fail400 and do not insert a publication; source does not implement
hosting uploads, DNS/domain deployment, cloud publication or an agent turn here.
Design Assist is a separately owned family, not a fake Site dependency.

Close fences new requests and cancels accepted work, sets both read and write
deadlines on the ORIGINAL response transport, closes only accepted original
bodies, and joins callbacks and handlers. Caller cancellation uses the same
bridge. Close never closes borrowed Design Hall/Bus/Store. Late requests receive
503 (HEAD body suppressed), and their unaccepted body remains caller-owned.

## Assertion mapping and evidence

Original leaf mapping is preserved byte-for-byte in `testdata/source.json` and
its source mapping script: 25 authored case links/146 source assert-macro sites,
not an independent expression-by-expression proof. In particular original HTTP
cases map to TestSourceInvalidSiteSaveIsRefusedByActualSharedService,
TestSourceZIPExportActualServiceRecordsPinnedPublish,
TestSourceLocalPublishPreviewAndPolicy, TestSourcePublishedPosterSurvivesThumbnailReplacement,
and TestSourceAssetSniffQueryAndBudgetBeforeRead. Original schema, theme, renderer,
archive and ZIP cases remain in their existing test files. Previous independent
HEAD length/Rust float/materialized-number fixes retain their immutable copied
assertions in review_regressions_test.go and docs/reviews/site-studio-review.md.

New helper tests add composition assertions, without replacing leaf assertions:

- TestSitesHostActualSharedServiceLocalPublicationZIPAndPreview: exact borrowed
  service, proof base dispatcher excludes Sites, actual local publication/two
  authenticated preview pages/CSP/version/HEAD, standard-library ZIP reader,
  persisted history, unsupported outward target leaves exactly two rows, all
  source method shapes, strict slash and surviving borrowed parents after Close.
- TestSitesHostRequiredSameAuthorityAndMarkerBeforeConstruction: nil/canceled
  lifetime, missing parent/policy, foreign auth/design and validation-copy refusal.
- TestSitesHostManagedMCPAndShareBeforeExtraction: actual private managed/root,
  MCP and share credentials fail at source policy before malformed JSON extraction.
- TestSitesHostCloseInterruptsOriginalBodyAndWriterAndJoins: caller/owner
  cancellation, actual blocked source extractor/history response and joined slow
  body-close callbacks, no ownership of late rejected bodies.

Tests-first missing-helper RED was observed. The same staged source then passed
private helper race3.883s using actual private SQLite/blobs/auth/roles and real
archive bytes. Worker ran no native/provider/CLI/helper/outward request or source
profile. App mounting, independent helper review, full markup differential,
scale and preserved browser/editor/screenshot behavior remain coordinator gates;
these results do not certify whole-product parity.


After coherent publication, full original leaf race replay passed Site3.602s,
Brand1.257s and DesignHTTP8.343s. Normal physical Sites+DesignHall host race
replay passed5.810s. All use the approved bounded wrapper and sqlite_fts5 tag.

Separate production-only `GOMAXPROCS=2 dev/go build -p 2 -tags sqlite_fts5 ./internal/daemon` exited0. No test-only symbols supply the helper.
