# PostgreSQL source regression fixes

This follow-up owns only the PostgreSQL package. It fixes seven mismatches
reproduced by an earlier read-only review; it is implementation verification,
not a separate final independent review or a whole-feature parity score.

Reference: `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`, source
postgres.rs, its pinned SQLx Postgres0.9.0 and Chrono0.4.45 behavior, and the
sqlparser0.63.0 Generic tokenizer. Original source/profile files were unchanged.

## Actual changes

- `driver.go` separates cache ownership from idempotent operation `poolRef`
  leases. Idle eviction drops only the cache reference; captured operations can
  acquire/finish. The final reference closes an uncached pool, background timeout
  reset owns its lease until release, and detached cleanup keeps its old pool
  generation. Explicit Close retains source force-close semantics.
- `New(parser sqlast.Parser) (*Driver,error)` requires a nonnil pinned parser.
  `run.go` calls `InjectRowLimitWithParser`; no production handwritten paging
  fallback remains. Parser failure does not run the user's statement.
- `config.go` retains source PGSSLROOTCERT trust when no nonempty inline CA
  overrides it, including SQLx CertificateInput's PEM/path distinction. Ignored
  CA material is not read in source unverified modes. Latest authorized Mozilla
  roots and existing direct-name/chain-only exceptions remain in effect.
- `helpers.go` validates JSON through strict serde semantics before materializing
  it, preserving source raw fallback for lone UTF16 surrogates or invalid JSON.
  Concrete arrays reject non-one lower bounds like SQLx Vec<T>; actual NULLs and
  unsupported dimensions still reach raw fallback. Chrono-expanded dates retain
  the leading positive sign, and values outside Chrono's representable date range
  use source raw fallback instead of inventing supported temporal values.
- Nonempty comment-only ordinary SQL goes through the native fallback when
  splitting yields no statements. Governed empty spans retain source rejection.

The seven original assertions are permanent in `review_regressions_test.go`,
with new constructor/reference cleanup only where the owned API changed.
Existing tests use explicitly labeled private fixture parsers for native
transport; lexical semantic cases consume actual pinned-worker recordings.
`testdata/nested-comment-oracle.json` is a byte-identical copy of the coordinator's
actual `reports/local/postgres-nested-comment-token-oracle.json`: it includes the
exact request/options, parser hello, returned tokens and binary SHA256. Generic
paging source recordings are retained under testdata as well. No production
lexer fallback, fake native success path, manifest or daemon change was added.

## Observed checks

All seven permanent regressions first failed semantically in
`/tmp/otto-pg-seven-permanent-red.log` (package0.324s). The required constructor
first failed compilation in `/tmp/otto-pg-required-parser-red.log`. An additional
out-of-Chrono-range DATE case first failed semantically in
`/tmp/otto-pg-chrono-range-red.log`. Existing source and transport assertions were
preserved; a detach test now compares underlying pool owners instead of distinct
lease wrapper pointers, preserving its original generation assertion.

Full scoped command:

```
GOMAXPROCS=2 dev/go test -p 2 -race ./internal/dbdrivers/postgres -count=1
```

Passed2.794s, exit0, `/tmp/otto-pg-seven-fixes-full-race.log`. This package now
contains53 top-level tests, including original native wire/TLS tests, seven review
regressions, parser dependency/failure, CA precedence, Chrono range and last-ref
pool lifetime checks.

The original `/tmp/otto-pg-independent-review-overlay.json` and its source remain
unchanged. A separate compatibility overlay adapts only construction and required
reference cleanup, retaining every original assertion. The full permanent suite
plus those original assertions passed3.795s, exit0:

```
GOMAXPROCS=2 dev/go test -p 2 -race \
  -overlay=/tmp/otto-pg-independent-review-api-adapted-overlay.json \
  ./internal/dbdrivers/postgres -count=1
```

Log: `/tmp/otto-pg-fixed-full-race-with-review-overlay.log`. All servers/files/CA
material were private temporary fixtures on allocated loopback ports. No user
DB/profile, real external endpoint, Keychain, Rust/native-binary execution,
manifest or daemon composition was touched. A separate reviewer must recheck
these changes; daemon composition must supply the actual shared parser.
