# Issues port evidence and host handoff

Source is `crates/otto-issues` plus the issue account repository and relevant
`otto-core` integration DTOs. `testdata/source-inventory.json` freezes source
file hashes, symbols, named tests and lexical assertion candidates;
`testdata/source-test-map.json` maps all 230 named source cases. Grouped tests
retain source assertions. This is not independent review or a claim that every
possible provider response has been certified.

The implementation includes the actual SQLite account repository; Jira and
Linear clients; provider-dispatching Tracker; Confluence client and read-back
verification; custom Markdown/ADF/storage conversions and validators; source
request/response Serde schemas; and the authenticated HTTP route family. There
are no canned provider implementations, Rust service calls, or new dependencies.

## Host integration

`clients := issues.NewClientPool()` followed by
`issueshttp.New(issueshttp.Options{Store: store, Repo:
issues.NewRepository(store), Secrets: secretStore, Clients: clients,
Resolve: resolveFullAuthContext, Guard: managedWriteAndCentralPolicy})` returns a handler with `Handles` and
`ServeHTTP`. Paths include `/api/v1`. Every dependency is required. `Guard`
receives the full matched source pattern and actual auth context. The handler
checks Issues view/edit grants and owner/root credentials, and rejects scoped
share/MCP-only tokens. The host supplies its existing full authentication and
managed-write policy. Source outward confirmation belongs to actual UI/product/
MCP callers; the HTTP family adds no invented confirmation parameter.

No service goroutines or per-handler shutdown hook are needed. The daemon closes
request admission, cancels/joins its accepted handlers, then calls
`clients.CloseIdleConnections()` before closing its store. The explicit pool owns
only that daemon's HTTP clients; no global shutdown touches other consumers.
`Options.Clients == nil` and existing public client constructors retain the
source process-shared bounded pool. Closing idle connections is concurrency-safe,
does not interrupt active requests, and does not make clients permanently closed;
host admission/drain supplies lifecycle ordering. Cursor caches remain bounded
process-shared leaves. The handler holds the host-owned store/secret store; it
must not close them. No Issues-specific
WebSocket event, account audit mutation or background worker is invented.

## Evidence

Initial repository/DTO/converter/client/HTTP missing-symbol or missing-route REDs
were observed before implementation. Further retained regressions cover ordered
Value iteration/first numeric story-point field/equal-name stable ordering,
strict positional/null/flatten model decoding, source UTF-8 path rejections,
route specificity and identifier suffixes, initial WHATWG URL normalization,
and cross-origin credential stripping through redirects. The unchanged redirect
counter test exposed a shared helper regression; plain reqwest allows ten
redirects (eleven requests), while the separately guarded source client retains
its own ten-request limit.

Latest full scoped verification:

```
GOMAXPROCS=2 dev/go test -p 2 -tags sqlite_fts5 -count=1 -race ./internal/issues ./internal/issueshttp
ok otto/internal/issues     5.612s
ok otto/internal/issueshttp 5.707s
```

Tests use migrated private SQLite files, private secret stores, and loopback HTTP
peers only. Jira checked creation and Confluence page/comment creation, update,
stale-version conflict, read-back mismatch and no-undo behavior run through the
actual handler. Linear transport, all methods, cursor walks, GraphQL errors and
mutations use its source `WithEndpoint` test seam; handler tests exercise Linear
provider refusals without contacting SaaS. The source code remains read-only.
No enterprise, cloud, publishing, UI, daemon, native worker or real credential
operation was performed for this port. Root owns daemon mounting and broader
integration, and independent review remains outstanding.

## Deliberately retained source behavior

* Raw ingress uses `orderedjson.Object`, preserving daemon `preserve_order`;
  duplicate Value keys replace in place. Typed DTOs use strict shared Serde
  schemas. Legacy typed Go maps have already lost insertion order and use the
  shared deterministic fallback; no Issues-only serializer remains.
* Source Markdown/ADF conversion limits are retained. Internally built ADF trees
  are consumed as values, without a new serialize/reparse JSON-depth limit.
* Enterprise HTTPS/private hosts remain valid. Atlassian cleartext is allowed
  only for literal loopback. Linear's production endpoint is fixed SaaS; its
  explicit alternate endpoint is the same private test seam as the source.
* Atlassian GET/HEAD retries rate limits once when the wait is at most ten
  seconds, including source unsigned parsing of a leading `+` in Retry-After;
  writes, verification reads, dev-status probe combinations, and all
  Linear GraphQL posts do not gain retries.
* Jira capped complete-comment walks report incomplete results; Linear's
  twenty-comment-page cap silently returns partial results, as in the source.
  Linear comments/history use lexical timestamp ordering, while Jira's newer
  comment handling compares parsed instants. A cursor walk cap is an error,
  never a successful empty-page fallback.
* Checked Jira creates verify but never delete a mismatching result. Linear
  checked creation rejects Jira-only request fields and has no read-back.
  Confluence malformed storage is refused; valid caller storage takes precedence
  over Markdown, and arbitrary supported macros remain valid.

## Scoped lifecycle regression evidence

`client_pool_test.go` first failed with missing `NewClientPool`, then passed its
focused race gate in 1.320s. Actual private TCP peers verify owned idle closure,
another pool reusing its original socket, an in-flight request completing through
a close, reusable clients, and concurrent cache lookups/closes. The HTTP boundary
first failed for missing `Options.Clients`; its actual Jira/Confluence requests
share the injected pool and dial a new connection after that pool is closed.
All original source assertions remain unchanged.

Independent review found `Retry-After: +3600` was parsed as the fallback one
second by Go's unsigned parser. The retained helper regression failed in 0.279s
before changing parsing to accept one leading plus, as Rust does. Its private
HTTP assertion verifies one 429 request, a `3600s` error and no retry/sleep.
