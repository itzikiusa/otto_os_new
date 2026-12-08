# UTC chrono timestamp primitive

This isolated package models the relevant **chrono 0.4.45** `DateTime<Utc>` and
`TimeDelta` behavior. It now supplies identity/auth/rbac timestamp fields; the integration has no
lossy GoTime fallback.
It introduces no database migration or dependency.

`Time` retains `(Unix second, nanoseconds)` with leap fractions up to
1,999,999,999, allowed only on second59. The source calendar bounds are
-262143 through +262142. `Delta` retains floor seconds + nonnegative nanos with
the source +/- i64::MAX milliseconds bounds; it can represent full calendar
span differences that exceed Go time.Duration.

- `ParseRFC3339` matches the strict stored-token parser: four-digit year and
  fixed-width components, T/t/space, Z/z, minute offsets including Unicode minus,
  arbitrary fractional digits truncated after nine, and second60 preserved.
- `ParseRFC3339Detailed` uses that SAME strict scanner, with Chrono's exact
  first-failure `*ParseError`/Display and `ErrSyntax`/`ErrRange` unwrapping. It
  accepts no relaxed forms. In particular, `yesterday` is premature input, not
  the relaxed parser's invalid-character error. Strict source validates the date
  before scanning time, fractional input before time construction, then offset
  syntax and trailing input before checking the final offset range. The legacy
  API retains its historical coarse validation stages: multiply malformed input
  can deliberately have a different source-detailed category while its original
  returned sentinel remains unchanged.
- JSON/text decoding matches chrono's serde/FromStr parser, which additionally
  accepts signed extended years, optional component padding/whitespace, `UTC`,
  and offsets without a colon. JSON null is rejected.
- `ParseSerdeDateTime` uses that same relaxed scanner and returns a typed
  `*ParseError` with source Display diagnostics. `ParseError.Kind` distinguishes
  premature input, invalid characters, range, trailing input and the source
  construction categories; `Unwrap` retains `ErrSyntax`/`ErrRange` checks.
  Existing strict `ParseRFC3339` and JSON/text entrypoints retain their exact
  coarse sentinel contracts. Typed JSON extractors own Chrono's expected label
  (`an RFC 3339 formatted date and time string`), paths and coordinates.
- `RFC3339` matches chrono AutoSi formatting with an explicit +00:00 suffix.
  JSON/text serialization uses Z and signed extended years, as chrono serde does.
- `Compare`, `Before`, `After`, `Equal`, `Unix`, `Nanosecond`, `LeapSecond`
  preserve source identity. Leap timestamps never alias ordinary next-second
  values. `ToTime` explicitly refuses a leap instead of hiding lossy conversion.
- `CheckedAdd`, `Sub`, `NewDelta`, `DeltaSeconds`, `DeltaDays`,
  `DeltaFromDuration`, `Delta.Neg` and `Delta.ToDuration` retain checked arithmetic
  and chrono's only-known-leaps assumption. Across a date boundary, source
  duration equality can coexist with distinct timestamp ordering.

Source grounding (all from the locally inspected locked dependency):

| Source | Behavior |
|---|---|
| `format/parse.rs:154`, `:230` | strict parsing and leap fraction |
| `format/parse.rs:585`, `:607` | relaxed FromStr grammar |
| `datetime/serde.rs:62`, `:93` | JSON parsing via FromStr, UTC conversion |
| `format/formatting.rs:504` | AutoSi/extended year/leap formatting |
| `naive/time/mod.rs:220`, `:430` | representation and leap validity |
| `naive/time/mod.rs:613`, `:741` | leap-aware addition/subtraction |
| `naive/datetime/mod.rs:513`, `:818` | source doctest fixtures and date arithmetic |
| `naive/date/mod.rs:2446`, `:2451` | calendar range |
| `datetime/mod.rs:200`, `:1480` | Unix-second identity and ordering |
| `time_delta.rs:45`, `:86`, `:311`, `:375` | Delta range and signed accessors |

Arithmetic and relevant parsing semantics are adapted under chrono's MIT license
choice; full attribution and license are in LICENSE. This package does not claim
the complete chrono timezone, strftime, calendar-month or scheduling API.

Tests were written first and the coordinator observed missing Time/parser/Delta
symbols before implementation. Initial Go/build commands were coordinator-owned;
the isolated primitive race suite passed in **1.229 s**. The coordinator then
observed four real identity/auth/rbac timestamp integration failures before the
strong-typed integration. The combined race verification then passed: identity 8.212 s, auth 18.222 s,
rbac 16.244 s, including leap SQL/JSON and strict hourly touch integration cases.

The additive diagnostic seam was written after its missing API was observed
RED. Its actual source date errors come from the coordinator's 702-row workflow
DTO oracle: `internal/workflows/testdata/state-oracle-output.jsonl`, SHA-256
`2946ba6b4c01ed120362b683cedd4dd52689f3215b54d7980da790b6c5452e47`,
input SHA-256 `8b68b97f5c85a02ff00239537ee204d808c7d45a2d577df57ab23c3f5b1d3dd9`.
The primitive tests retain six exact plain-Serde cases (state0435,0447,0459,
0471,0483,0495); their error suffixes are premature end, invalid characters,
or range. Broader source-inspected cases retain immediate numeric setter
failures, offset/fraction scanner failures and trailing-before-calendar error
ordering. These extra cases are code-grounded assertions, not additional
executed Rust oracle rows. The complete workflow DTO oracle is owned and run by
its consumer. Source `TooLong` displays **trailing input**, distinct from a JSON
deserializer's **trailing characters** error.

No separate parser or post-failure string classifier was added. Scanner stages
produce diagnostic kinds directly; legacy mode keeps its existing coarse
failure stages. No existing acceptance behavior changed. The full isolated
race gate passed in 1.246s (`/tmp/otto-chrono-diagnostic-green.log`). The authorized
focused consumer race gate passed chronotime 1.239s, identity 1.890s, auth 1.626s,
rbac 1.234s and gRPC jsoncodec 1.443s
(`/tmp/otto-chrono-diagnostic-consumers-race.log`):

```
GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/chronotime ./internal/identity ./internal/auth ./internal/rbac ./internal/apiclient/grpc/jsoncodec -run 'Chrono|Timestamp|Leap|SerdeDateTime|SourceAdditionalOracleCorpora|SourceProstReflectJSONOracle' -count=1
```

Inspected chrono0.4.45 source SHA-256:

| File | SHA-256 |
|---|---|
| `format/parse.rs` | `0114cc8f7cee11af7fd091f874c609c71e2ba094e2d793459f440150bb3cb1ed` |
| `format/scan.rs` | `100da6368c449f45b26c44ffe29892d91f814a3bc98ed0cd1c3679e2852b7b56` |
| `format/mod.rs` | `485fdb1e2a85d72114e41f15a632d0c53cc4114fd4c381014aaf91e9c2f691af` |
| `format/parsed.rs` | `369844ce5079271e526b8420b70d25a69dbfc8dc6ad2a534ea36fd9e80edd093` |


Strict detailed observer tests first produced undefined-API RED. All 56 literal
rows from Chrono0.4.45 `format/parse.rs::test_rfc3339` are retained in
`testdata/strict-rfc3339-source.json`, with source file hash and row locations.
These are a static original source table, not executed Rust oracle output.
Additional tests cover precise failure precedence, strict-vs-Serde rejection,
leap/fraction/Unicode-minute-offset boundaries and unchanged coarse sentinels.
Before refactoring, an actual pure Go run captured a deterministic digest of
4,321 dense malformed/accepted inputs against the untouched legacy parser. The
same digest passes the shared-scanner refactor; it covers accepted values and
exact sentinel identity, not only rejection. Full physical package race passed
1.242s and separate production-only `dev/go build -p 2 ./internal/chronotime`
exited0 (GOMAXPROCS=2). Source mapping and hashes are in
`testdata/strict-diagnostic-provenance.json`. No Cargo rebuild, process/provider,
network or user-profile access occurred. This is authored bounded evidence;
independent review and consumer integration are separately owned.
