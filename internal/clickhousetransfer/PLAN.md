# ClickHouse transfers: proposed implementation boundary

Status: architecture approved; implementation in progress, 2026-10-23. URL byte
transport, owned spooling and concrete DB orchestration are physical; driver raw/
columnar implementations and full integration verification remain in progress.
No public routes are mounted by this package. This extends the accepted user brief in
`docs/plans/clickhouse-transfers.md`; it is not frozen Rust parity.

## Existing ownership and implementation

- `internal/dbdrivers/clickhouse/{driver,connections,http,native,streaming}.go`
  owns actual transports, HTTP authentication/TLS, native typed blocks, cached
  sessions/operation leases, lifecycle and query cancellation. Its six-format
  `ExportToWriter` is a separate legacy cell-export path; it must not implement
  this raw feature through JSONCompactEachRow or a row/cell conversion.
- `internal/dbviewer/{resolve,native_access,query,export,eligibility,guards}.go`
  owns secret resolution, tunnels, selected-database scope, source resource
  operations, native credential ceilings, production/agent write policy, repeated
  eligibility and connection retirement. No raw config/credential getter should
  be exposed to this package.
- `internal/aws/{service,credentials,s3,s3_stream,native}.go` owns SecretStore,
  access/profile/assume-role/session-token resolution and endpoint/region rules.
  Existing S3 GET presigning uses the real CLI. Existing upload needs known size;
  existing streamed download has a 2GiB source cap. Those limits remain visible,
  and are not claims about general cloud service limits. The existing native
  Authorization helper signs an empty query and is unsuitable for query presigns.
- `internal/netguard` owns user-URL policy and rebinding-safe clients. Explicit
  configured connection/account endpoints and their legitimate local/SSH access
  must retain their existing carveouts. New client-mediated supplied URLs use the
  approved URL client policy, without changing presigned path/query bytes.

## Transport capability contract

| Selected plane | Raw import/export | Other transfer paths |
| --- | --- | --- |
| Configured ClickHouse HTTP(S) | Actual server FORMAT byte streams | Governed server-side SQL |
| Existing native protocol | Typed ch-go columnar bulk; arbitrary FORMAT bytes require an additional codec | Governed server-side s3/url SQL |
| Explicit optional native client adapter | Proposed official clickhouse client codec/process | Requires managed binary, compatible format support and actual DB-owned leases/auth |

No guessed HTTP port, implicit alternate connection, or silent transport switch.
The user explicitly requested ch-go columnar performance. Native bulk therefore
gets a dedicated typed block input/output pipeline in the driver, retaining all
current complex-type codecs; it never crosses interactive rows/cells, JSON or
reflection conversion. A native-format file codec is advertised only when its
actual complete block/type implementation is available. Arbitrary CSV/Parquet/
other native-only local file formats need a real codec implementation or the
optional official client; the native typed-block capability must not be reported
as universal arbitrary FORMAT byte support.

The optional native client is a separate capability, not a completed adapter.
Official client documentation supports batch input/output formats over native TCP;
older client codecs can differ from the server, so both capabilities must be checked.
Root owns binary/version/manifest approval; no downloaded tool or existing profile
will be used in this package's tests. Existing user-installed tool discovery is
read-only evidence, not approval to mutate or use its profile.
[Native protocol](https://clickhouse.com/docs/concepts/features/interfaces/tcp),
[official client](https://clickhouse.com/docs/concepts/features/interfaces/client).

## Concrete API proposal to freeze with owners

Driver-owned frozen leaf types in `internal/dbdrivers/clickhouse/transfer_types.go`
(owner inventory_tests),
with implementation on `*clickhouse.Driver`, rather than expanding every engine:

- `FormatInfo{Name, Input, Output}` plus optional discovered schema/random-access/
  content-type metadata, whose absence stays unknown.
- `RawCapabilities{Transport, Import, Export, NativeBlocks, NativeFormats, Framing, Reasons}`. Structured
  reasons identify unsupported native raw bytes, missing schema/settings or
  unavailable server framing. Server format support and transport support differ.
- `RawOptions{Format, Settings, InputEncoding, OutputEncoding, QueryID}`. Artifact
  encoding and network compression are distinct. No automatic gzip decompression
  of the requested artifact, or reuse of preview/row caps.
- `RawImportRequest{Database, Table, Columns, Options}` and
  `RawExportRequest{Database, Statement, Options}`. The driver builds and quotes
  insert identifiers and applies the requested output FORMAT through real AST
  handling. Scalar format settings are encoded as settings, never executable SQL
  snippets. Options cannot override service-owned readonly/auth/scope controls.
- Native block API proposal from driver owner:
  `NativeExportBlocks(ctx,cfg,statement,consumer(context.Context,NativeBlock)error)`
  and `NativeImportBlocks(ctx,cfg,insertSQL,producer(context.Context)(NativeBlock,error))`.
  NativeBlock holds typed proto.Input-compatible columns, row count and types
  with ownership bounded to each callback. These are stream producer/consumer
  callbacks around actual driver execution, not injectable successful engines.
  Retain LowCardinality dictionaries and typed vectors; the legacy Row() and LC
  value materialization paths cannot be reused for native bulk. Native file
  codecs must handle negotiated BlockInfo, custom serialization and compression;
  TCP wire block bytes cannot simply be concatenated into a Native format file.
- `DiscoverFormats(ctx,cfg)`, `RawCapabilities(ctx,cfg)`,
  `RawImport(ctx,cfg,request,io.ReadCloser)`,
  `RawExport(ctx,cfg,request,io.Writer)` return raw bytes and optional server row
  counts, never inventing row counts by counting newlines. Cancellation closes
  stream ownership and executes the real query cancellation path.

DB-service-owned wrappers (owner state_inventory) accept connection/user IDs and
requests, never return resolved config, and hold actual driver/tunnel leases.
Wrappers run source gates before execution, periodically and at completion.
Export uses db_export/guardExport/native readonly. Import requires the existing
mutation/db_data authorization as determined by the real operation classifier,
selected-database scope, native privilege ceiling and approved source write flow;
a ConfirmWrite boolean cannot bypass enforced production review. Local host
paths require source root permission; browser streams do not become host paths.
Exact signatures freeze after the driver types, before implementation tests.
The same ownership wrappers govern typed native bulk. Native block streaming is
owned entirely by the driver/ch-go leaf: column buffers and backpressure remain
columnar until an explicitly selected real file codec or destination consumes
them. No generic per-row transfer facade substitutes for that path.

This package owns `Service` with concrete DB and AWS services plus the actual
state store/current-user repository for shared authorization, job lifecycle, byte
progress, source/destination plumbing,
owned spooling and redacted state. Proposed methods: `Capabilities`, `StartImport`,
`StartExport`, `Get`, `Cancel`, `Close`, and stream input/output attachment. Job
identity includes owner+connection; every lookup/cancel/download reauthorizes.
Jobs report pending/running/succeeded/failed/canceled, byte and optional row counts,
transport/format/encoding and whether partial external effects may exist. Error
and URI fields are scrubbed; credential-bearing request objects are memory-only,
nonserializable values. Exact external route/UI contracts remain root-owned.

## Server discovery and HTTP integrity

Read the actual server's `system.formats` input/output flags. Discover optional
columns before selecting newer metadata; do not ship a fixed format allowlist or
turn a catalog error into invented CSV/JSON support. Schema and format settings
are explicit request prerequisites and returned server errors remain actionable.
[system.formats](https://clickhouse.com/docs/reference/system-tables/formats),
[format catalog](https://clickhouse.com/docs/reference/formats).

Use validated JSONEachPacketBase64 framing when supported. Decode payload bytes
without text conversion; require terminal final progress counters, and fail on
exception, truncation or missing success terminator. For JSONCompactEachRow-family
plain artifacts include only data packets; the documented totals/extremes rule
otherwise applies. No-framing servers expose reduced capability: HTTP200 and
wait_end_of_query are not a proof of binary success. HTTP content encoding is
separate from chosen file encoding. Exact handling of legacy tagged exceptions is
an additional researched/tested capability, not an assumed fallback.
[Framing](https://clickhouse.com/docs/concepts/features/interfaces/framing-formats),
[HTTP compression/errors](https://clickhouse.com/docs/concepts/features/interfaces/http).

## S3 and presigned URLs

Client-mediated transfer is separate from server-side s3/url SQL. It uses real
AWS account identity and separately rechecks AWS read/write resource permissions.
Physical `aws.CheckAccount(ctx,store,currentUser,account,operation,&bucket)` is
reused along with actual AwsS3 View/Edit grants; reload current user for periodic
stream checks (including idle ticks), matching source access::guard_body. Require
s3_read for import/GET presigning and s3_write for export/PUT presigning. Destination
requests carry an explicit overwrite choice, preserving source conflict on an
existing object unless authorized replacement was selected; audit actual transfer
outcomes. Supplied URLs cannot be assumed to permit HEAD preflight or conditional
PUT: expose their operation/precondition limitations explicitly rather than silently
claiming overwrite protection.
Server-side SQL stays on the actual query engine, using explicitly selected named
collections or approved parameter binding; no account key/token or presigned URL
is interpolated into generated SQL or saved app history. Server-side credential
and query-parameter logging constraints need explicit treatment before enabling
that generated flow. General user-written SQL keeps its source authorization.
[s3 syntax/temporary tokens](https://clickhouse.com/docs/reference/functions/table-functions/s3).

AWS owner must supply a query-aware GET/PUT presigner for custom endpoints, region,
object paths and temporary credentials, plus exact signed headers/expiry. Existing
GET-only PresignS3 is not a PUT signer. Do not duplicate its credential store or
adapt the empty-query signer. Supplied URLs retain their exact signature/query,
method and signed headers; do not assume HEAD, GET and PUT share authorization,
or retry a different method/redirect silently. Presigned URLs are bearer secrets.
[Presigned operations/expiry](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html).

Unknown export length into a single presigned PUT requires explicit bounded,
owned temporary spooling to know Content-Length and verify CH completion before
upload. Known-length streams verify exact length. A presigned single PUT does not
provide multipart creation/part signatures/completion/abort. Large multipart use
must go through the existing AWS upload service or a real AWS-owned multipart
adapter, with all required operation signatures and abort cleanup. Upload limits
come from that concrete path's capabilities. Current official multipart limits
are 10,000 parts and 5 MiB–5 GiB per nonfinal part; do not equate existing source
5GiB UI cap with a general maximum object size.
[PutObject length](https://docs.aws.amazon.com/AmazonS3/latest/API/API_PutObject.html),
[multipart limits](https://docs.aws.amazon.com/AmazonS3/latest/userguide/qfacts.html).

Spool max bytes/disk admission are explicit configuration, measured separately
from build data. Use bounded copy buffers/backpressure, cleanup on error/cancel,
and an owned restrictive temporary root. No automatic import retry after partial
INSERT or external upload ambiguity: return the partial status; a fresh attempt
must reauthorize. Export retries must re-run or replay an explicitly retained
verified spool and must not leak stale presigns into job history.

## Tests and pending architecture decisions

First tests: private protocol peers for text/arbitrary binary/invalid UTF8, gzip,
framing final success/exception/truncation, schema/settings errors, early upstream
closure, write failure, backpressure, cancellation and retired connection leases.
Then real owner services with isolated state/SecretStore and signed local peers
for S3 paths, temporary tokens, expiry, headers, length, denied account scope,
spool bounds/cleanup and partial writes. Original CH assertions remain untouched.
Measure actual native and HTTP throughput, allocations, retained/peak RSS and
backpressure with wide/nullable/array/map/decimal/date-time/complex-type data;
record transport, format, compression, chunk size, row/byte counts and engine
versions. Do not discard supported types merely to remove the existing complex
column-codec leaf dependency. Benchmarks use real isolated engines, not protocol
peer throughput as a substitute.

Actual isolated ClickHouse and S3-compatible round trips, UI/API flows and native
client validation are separate required acceptance stages, owned with root.

The driver leaf signatures, six DB-service scope wrappers, AWS query-aware
GET/PUT signing and explicit HTTP transport are physical. Raw completion supports
framed final progress or verified tagged HTTP EOF; ordinary status200/EOF is never
accepted. Root still owns real-engine acceptance, public routes and any optional
native client/file codec. No native arbitrary-format codec is implied by typed
block callbacks.


## Implementation evidence so far

`url.go` uses the actual caller-composed HTTP client policy and the AWS-owned
S3SignedURL DTO. It preserves signed method, escaped URI/query, host and required
header values, disables automatic compression on its cloned standard transport,
never follows a signed redirect, and retains cancellation identity while exposing
only redacted phase/status errors. Binary and invalid UTF-8 artifacts remain raw.
Known-length PUT verifies EOF, including short/overlong/zero and signed-length
mismatch. Test-first missing API RED became focused race GREEN 1.442s; an added
signed-empty-Accept-Encoding regression first failed (identity substituted), then
became GREEN 1.446s after preserving the exact header without gzip auto-decoding.

`spool.go` owns private mode0600 files under a mode0700 configured owned root,
uses a 64 KiB buffer and per-artifact explicit byte limit, exposes seekable readers,
and removes its own partial/complete files on failure/cancellation/Close.
`service.go` delegates concrete DB scope/lease wrappers. Source GET is lazy, so
an access denial never fetches the object. Export uses a backpressured pipe into
the bounded spool and requires verified final completion before single PUT. Native
block methods delegate typed streams unchanged; they do not synthesize codecs or
successful engine responses. The synchronous APIs and bounded async job APIs are physical; public routes
remain coordinator-owned. `ImportBlocks`/`ExportBlocks` preserve the real typed
native callbacks without materializing cells or dictionaries here.

Actual-service tests use isolated SQLite, real identity/secret stores, all five
concrete drivers, private HTTP peers and the owned prebuilt SQL syntax worker.
They first failed on missing Service/New/Options. The next run found an invalid
new fixture tls:false; using the real source-default absent TLS corrected the
fixture. The following build stopped on a concurrent Go compiler/import snapshot failure
(`aws/metrics` could not import standard `errors`, empty open path); exact command
and explicitly unattributed receipt snapshot remain in
`testdata/cache-failure-20261023.txt`. Root froze the contemporaneous metrics edit,
then the exact unchanged replay compiled successfully. No cache deletion/reset
was used, and no proven cache-corruption claim is made.

The full package race gate with the owned syntax worker passed in 10.758 s on
2026-10-23. This includes actual scoped DB export to framed and tagged HTTP
protocol peers, binary and empty artifacts, late exceptions and partial spool
cleanup, actual identity/grants and denied source access, real AWS SecretStore
and query signing, explicit private executable CLI upload, overwrite Conflict,
actor revocation after complete upload acknowledgement, and idle response
cancellation. The final/idle revocation tests first failed with successful 4-byte
publication and an indefinitely waiting response; the shared streamguard lease
now remains alive until the complete destination acknowledgement and is joined.
The final DB scope uses `db:<database>` explicitly.

`S3Destination.Mode` is required: `presigned-put` is one generated signed PUT with
exact length; `cli-managed` uses existing AWS `UploadS3Stream`, which may use CLI
multipart. No automatic fallback occurs. Account-backed overwrite defaults false
and uses the existing source object-existence check; a supplied third-party PUT
URL cannot imply permission to HEAD or manage multipart. Every account-backed
publication reloads current account/bucket grants before credential resolution
and throughout the response. A verified bounded spool is removed on every exit.
No retry is performed after possible partial database/object effects.

Async jobs require the actual host-composed original-credential authorizer;
nil authorizers are refused. Accepted jobs detach from the initiating request
while carrying its request-credential ceilings. Existing streamguard timing also
checks idle/queued jobs, original token expiry/revocation and account resources.
The retained-job limit defaults to 128 and active async concurrency 2, both explicit
options. Progress reports actual spool/upload bytes and optional server row counts;
failed/canceled started jobs conservatively report possible partial effects. Job
snapshots serialize neither signed URLs, headers, tokens nor credentials. Account
bindings are private and checked again for owner snapshot access. `Close` cancels
and joins accepted jobs before closing owned URL idle connections; the host closes
the shared AWS service afterward so its multipart cleanup is joined.

Remaining acceptance obligations: isolated actual ClickHouse/native and compatible
S3 round trips; type/Decimal fidelity, throughput, allocations, peak/retained RSS,
backpressure and full cancellation against real engines; current AWS credential
or endpoint generation checks during publication (an AWS-owned opaque resolved
generation seam can be additive; ambient CLI profile credentials cannot be proven
stable from an unchanged `AWS_PROFILE` environment alone, and legitimate profile
transfers remain supported); public route/UI/auth lifecycle composition. Driver-owner compressed-input and
gzip/zstd output tests are separate evidence; this package's current actual-service
gate does not claim real compressed-engine acceptance. No live cloud/user profile
or original daemon was contacted.


`ImportS3Source`/`StartImportS3Source` now take explicit `S3Source` modes
`presigned-get` or `cli-managed`, each with a positive `MaxBytes`. CLI reads use
the actual AWS-owned `DownloadS3Transfer`, not the frozen console downloader;
its status-aware EOF propagates a failed child after an output prefix. Both open
lazily after DB authorization and reload current account/bucket authority while
streaming. The private executable success, exit 23 and HEAD-over-budget fixtures
first encountered missing source APIs, then passed the focused race gate in 3.317 s.
Queued source jobs also terminate on real account deletion without starting the
operation or reporting partial effects (focused race in 2.086 s).

Convenience `ImportURL`/`ImportS3` use the configured spool artifact maximum as
their input byte budget. Their actual-service regression first reproduced both
accepting 6-byte input under a 4-byte limit with final completion. The shared bounded
reader now probes one extra byte and returns PayloadTooLarge rather than normal
EOF; private full DB/URL/account regressions passed in 2.995 s. It does not buffer or
decompress artifacts and removes no source objects. All transfer-body limits
apply to artifact bytes, separately from database row limits or transport framing.
The final complete scoped race command was:

```
GOMAXPROCS=2 OTTO_SQL_AST_TEST_BINARY=/Users/otto-dev/claude_ade_new/.cache/rust/sql-ast/debug/otto-sql-ast dev/go test -p 2 -race ./internal/clickhousetransfer
```

Observed result: `ok otto/internal/clickhousetransfer 10.758s`, exit 0, all tests
executed with the real owned prebuilt parser, no skip or test exclusion. Root still
owns real-engine/cloud-compatible acceptance, route DTO JSON names and public
mounts. Driver leaf request structs are internal Go types; a future HTTP adapter
must define explicit external snake_case DTOs instead of decoding those leaf
structs directly.


## Additive HTTP handoff

The separate `internal/clickhousetransferhttp` module now owns explicit DTOs and
new routes; its CONTRACT.md is the additive external contract. Original database
transfer routes remain separate. Narrow real service helpers `ImportReader` and
`ExportWriter` support streaming browser/file adapters, preserving bounded input
and verified spooling before the first output byte. `RunAuthorized` reuses the
original-credential guard for synchronous operations instead of an allow callback.
Actual revoked-token blocked-operation regression first failed on missing API,
then passed. Browser/file helper tests also observed missing APIs then passed.

`begin` now independently uses `DB.AdmitOperation` for full transfer ownership,
including jobs detached from the HTTP request. A private actual DB-close regression
first showed Close returning with a live PUT and an owned spool; after integration
it passed in 1.784 s. Ownership releases only after final peer ACK/error and cleanup.
The host still closes transfer before shared AWS/DB; DB lifetime fencing now also
covers separately owned publication instead of relying solely on native query
leases. No private connection config or credential is exposed to the HTTP adapter.


Source account authority and signed byte fidelity require two explicit host
transports: guarded URLs for incoming arbitrary grants, and AccountURLs only for
currently authorized URLs generated internally by actual AWS.PresignURL. The
latter preserves legitimate configured HTTP loopback/HTTPS private S3 accounts,
without importing the API client's workspace-only allow_local into global policy.
Nil AccountURLs aliases URLs; there is no implicit plain-client creation. Distinct
owned cloned transports are both closed, pointer aliases are not double-closed.
The actual static-account/private endpoint regression passed in 2.388 s and proves
public ImportURL cannot reuse even that same real private signed URL to bypass
the guard. CLI mode stays explicit/source CA-aware; per-account CA bundle loading
for the plain presigned path is not claimed.

Review also found service PresignURL's zero expiry defaults to 3600 before pure
SignS3URL, while an earlier new HTTP test mistakenly applied the pure function's
zero refusal to the service DTO. An independent source-default HTTP RED reproduced
the restriction. The adapter now accepts zero/omitted and rejects only expiry
above 604800; no original source assertion was changed. Actual signer/store query
checks pin X-Amz-Expires=3600.

Final outbound-policy scoped gate after the netguard-owned signed-client flags:
`dev/go test -p 2 -race ./internal/clickhousetransfer ./internal/clickhousetransferhttp`
with GOMAXPROCS=2 and the owned actual parser environment passed in 15.526 s/7.436 s,
exit 0. The semantic guarded-URL RED (cleaned path, changed signed Host, decoded
artifact) is retained with identical assertions; only client construction now
selects PreserveSignedURLBytes and DisableCompression. Actual supplied private
URLs remain netguard-blocked even when the identical signed URI was generated
from an authorized account; only internal account-origin operations use AccountURLs.
