# Additive ClickHouse transfer HTTP contract

This is an approved new feature, not a claim of Rust endpoint parity. The existing
source routes `/connections/{id}/db/import`, `/db/export`, and `/db/export-to-path`
remain unchanged. All paths below have the `/api/v1` prefix.

| Method | Path | Result |
|---|---|---|
| GET, HEAD | `/connections/{id}/db/transfers/formats` | Live server format array: `name`, `input`, `output` |
| GET, HEAD | `/connections/{id}/db/transfers/capabilities` | Explicit transport capabilities |
| POST | `/connections/{id}/db/transfers/import` | URL/S3 job 202, local-path result 200 |
| POST | `/connections/{id}/db/transfers/export` | URL/S3 job 202, local-path result 200, or binary browser download |
| POST | `/connections/{id}/db/transfers/upload` | Synchronous streaming multipart browser import |
| GET, HEAD | `/db/transfers/{job_id}` | Current owner-only job snapshot |
| POST | `/db/transfers/{job_id}/cancel` | Cancel and join the current owner's job |

Formats/capabilities optionally accept `?database=<raw database name>`. Metadata
comes from the actual selected connection/server. It is not a static catalogue.
Native-only connections do not silently acquire HTTP ports or credentials. Typed
native block callbacks remain real internal service APIs. Explicit host opt-in
provides only the verified identity/revision-0 Native file codec; no external
native-client executable or arbitrary server-format codec is implied. The
additive `file_formats` capability entries carry exact input/output directions,
input/output artifact encodings and a format-settings flag. The complete server
format catalog stays separate. Native opt-in exposes only Native/identity with
settings disabled; ordinary native drivers remain unavailable for file transfer.

## Authentication and lifetime

`New(Options)` requires real transfer, database and state services, an authenticated
`Resolve`, and the actual host `Authorize(*http.Request, auth.Context)` policy.
Neither callback has a default allow path. MCP-only credentials and session-share
credentials (including pending OTP) are rejected. Current identity/global Database
grants, source workspace/legacy roles and actual resource/native credential scopes
remain authoritative. The host callback supplies source managed-session/read-only
route restrictions. Import requires `db_data`; export requires `db_export` and a
read-only statement. Metadata requires actual metadata authority.

Every request and detached job resolves its original credential again through the
real host callback. Accepted jobs carry credential ceilings but detach from the
initiating request's cancellation. No URL, token, header or credential is serialized
in job snapshots. A different owner receives 404 after ordinary feature admission.
Account-backed job lookup and live execution also recheck the current account and
bucket grants. Legitimate profile accounts remain supported; unchanged ambient
`AWS_PROFILE` does not prove underlying external credentials did not rotate.

The host selects an explicit owned spool root and artifact byte budget. The module
does not select a user profile or a guessed source UI limit. Transfer lifetimes
independently admit actual DB ownership through peer ACK and spool cleanup, so
DB Close also fences/cancels/joins publication stages after the query has ended.
Close transfer before the shared AWS service; transfer does not own shared AWS.

Response-writer middleware must preserve `http.ResponseController` access, normally
through `Unwrap`. On live-context cancellation, read/write deadlines unblock real
HTTP sockets. An interrupted binary response is aborted, never followed by JSON
inside the artifact or a successful truncated EOF.

## Request DTOs

JSON requests use explicit snake_case fields, not driver leaf structs. JSON body
limit is 2 MiB; unsupported media is 415, oversize is 413, and malformed/invalid DTOs
are 400. Unknown fields, differently cased names, duplicate known fields, mixed
endpoint discriminants, nonstring settings/header values and protected server
control settings are rejected before database/source I/O. The shared pure driver
setting validator supplies the same execution policy without duplicated rules.

Export example:

```json
{
  "database": "analytics",
  "statement": "SELECT * FROM events",
  "format": "Parquet",
  "settings": {"output_format_parquet_compression_method": "zstd"},
  "output_encoding": "identity",
  "destination": {"kind": "download"}
}
```

Import uses `table`, optional string `columns`, `format`, string-valued `settings`,
`input_encoding`, `confirm_write`, and `source` instead of statement/destination.
Confirmation is honored only for a person credential, preserving the actual
production/agent write gate. `query_id` and connection/security settings are
service-owned. `input_encoding`/`output_encoding` are explicit `identity`, `gzip`,
or `zstd`; they describe artifact bytes, separately from HTTP protocol framing
and compression internal to formats such as Parquet.

Endpoint alternatives:

- `{"kind":"url","url":"https://…","method":"GET or PUT","headers":{…}}`.
  Direction must match GET import or PUT export. URL/header values are sensitive
  incoming body data only. No signed redirect, credential substitution, implicit
  HEAD, multipart operation or transport fallback occurs.
- `{"kind":"s3","account_id":"…","bucket":"…","key":"…","region":"…",
  "mode":"…","path_style":false,"headers":{},"expires_in":600,
  "max_bytes":1073741824,"overwrite":false,"content_type":"…"}`.
  Import mode is `presigned-get` or `cli-managed` and requires positive max_bytes.
  Presigned expiry above 604800 seconds is rejected before query. Omitted/zero
  expiry preserves the actual account service default 3600 seconds.
  Export mode is `presigned-put` (one exact-length signed PUT) or `cli-managed`
  (actual existing AWS CLI managed multipart). Credentials come only from the
  actual account service/SecretStore. S3 overwrite defaults false and uses the
  existing object-existence check. No implicit fallback or partial retry occurs.
- `{"kind":"local_path","local_path":"~/exports/data.bin","overwrite":false}`.
  This is an Otto host path, gated by actual `RequireLocalPathAccess`. Existing
  source root/current-account and host central policy rules apply. Home expansion
  uses injected Home and preserves OS symlink/`..` semantics. Export uses a sibling
  private temporary artifact and publishes only after verified complete success;
  overwrite defaults false. Existing source file endpoints remain compatible.
- `{"kind":"download"}` selects browser export. The body is raw artifact bytes,
  `application/octet-stream`, with a fixed attachment filename. It is not a JSON
  cell exporter. A successful response includes the
  `X-Otto-Transfer-Completion` trailer (`framed-final-progress`, `tagged-http-eof`, or `native-end-of-stream`).
  Clients must require complete transport and the completion trailer before
  treating a streaming download as successful. Query failure emits a problem
  response before any artifact byte; later socket/policy failure aborts transport.
- `{"kind":"upload"}` selects browser import through the multipart route only.
  First part must be `request` JSON (at most 64 KiB), second must be `file`. File
  names are ignored. Bytes stream under the configured artifact bound, without
  row/cell conversion, artifact decompression, whole-file buffering or temporary
  multipart file parsing. An oversized/refused part closes the raw transport;
  `multipart.Part.Close` is not used to drain the untrusted remainder. An extra
  part after an already executed INSERT returns 400 with
  `may_have_partial_effects:true`; it must not be retried automatically.

Successful synchronous result:

```json
{"bytes":4096,"rows":null,"query_id":"owned-query-id","completion":"tagged-http-eof"}
```

Unknown byte/row counts are null, never invented. Job responses use the actual
transfer Job DTO: ID/connection/direction/format/state/stage, actual processed byte
count, optional rows/timestamps/redacted error, and conservative possible-partial-
effects flag. A failed import or publication can have external effects even when
its response is an error; no automatic retry is made.

## Evidence and remaining integration

Tests use actual SQLite/auth/identity/resource services, all five concrete DB
drivers, owned prebuilt SQL parser, and private HTTP/OS fixtures. No original
profile, live AWS or external engine is used. Meaningful RED cases included
missing constructors/local-stream APIs, protected settings, draining oversized
multipart bodies, upstream error reclassification, blocked TCP read/write after
credential revoke, cleaned symlink traversal, host file opening before write refusal and invalid
presigned lifetimes. Focused corrections passed;
final combined race result is recorded after the last gate below.

Root owns daemon registration, explicit deployment budgets, actual engine/S3
acceptance, native bulk performance/Decimal coverage and frontend composition.
This module does not claim those gates from protocol-peer tests.

Final scoped verification (2026-10-23):

```
GOMAXPROCS=2 OTTO_SQL_AST_TEST_BINARY=/Users/otto-dev/claude_ade_new/.cache/rust/sql-ast/debug/otto-sql-ast dev/go test -p 2 -race ./internal/clickhousetransferhttp ./internal/clickhousetransfer
```

Observed exit 0: HTTP adapter 7.590 s, transfer service 13.112 s. All ordinary tests ran
with the owned actual parser; no exclusions, real cloud calls or original-state
access. In addition to protocol peers, read/write cancellation tests use actual
TCP backpressure/idle streams and real auth-repository token revocation. Source
host symlink traversal and pre-file-open mutation guards use private OS fixtures.
No daemon route registration is performed by this package.


## Explicit outbound authority separation

The host supplies guarded `Options.URLs` for arbitrary incoming URL grants. It
separately supplies `Options.AccountURLs` for actual configured AWS account
origins; nil aliases URLs and never creates an implicit private bypass. Only
internal account-authorized GET/PUT presigns generated by the real AWS service
select AccountURLs. The body cannot select it with a supplied signed URL, header,
workspace flag or URL substring. Real netguard tests verify that replaying the
same private signed URL through ImportURL remains blocked while authorized
account GET/PUT succeeds. Caller account/bucket authorization, no redirects,
exact escaped URI/Host/method/header signatures and live checks remain in force.
The service closes both distinct owned cloned transports safely even when the
Options pointers alias; the host separately closes original guarded pools.

Generic API-client `api_client.allow_local` is not reused: source scopes it to
API-client requests. Source AWS endpoint validation intentionally permits HTTP
loopback and HTTPS VPC/private account endpoints. A bounded plain account client
retains those destinations without removing arbitrary-URL guard policy. Explicit
CLI mode retains its own source endpoint/credential/CA behavior; a fixed plain
presigned client does not imply per-account AWS_CA_BUNDLE loading. No TLS verify
opt-out or automatic CLI fallback is introduced.

Generic guarded clients WHATWG-canonicalize ordinary API-client request targets
and may automatically decode response bodies. Signed byte transfers need the
netguard-owned opt-in PreserveSignedURLBytes/DisableCompression client settings;
existing generic clients stay unchanged. The owner controls this leaf extension
and the host composes it explicitly. Tests use actual guard address checks with
only private fixture dials, never real public connections.

Outbound-policy follow-up verification: the generic guarded client first failed
an actual signed-transfer fixture by cleaning `//../`, lowercasing the signed
HTTP Host and decoding gzip artifact bytes. Only the fixture's client construction
changed to the netguard-owned explicit signed settings; all byte/URI/Host/header
assertions stayed. Final combined race passed transfer 15.526 s/HTTP 7.436 s, exit 0.
Actual account/private GET+PUT, ungranted denial, generic supplied-private-URL
refusal and account-service zero-expiry default 3600 are included. This is private-peer
proof, not a real cloud or deployment acceptance claim.
