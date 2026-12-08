# ccusage comparison leaf

Pinned source: `crates/otto-usage/src/ccusage.rs`, revision
`1f2ef5417569cd885d4768c34f10deca770c4b6d`, SHA-256
`ff0624511f0d1511cff72bd451c83f506fec8159c5f54a1840c22c1614c020f2`.
This matches the parent `SOURCE_INVENTORY.json`. DTOs mirror the corresponding
`DailyModelUsage`, `TokenTotals`, and `Ccusage*` declarations in source `types.rs`
(SHA-256 `245f69926909d214bcf6f84406eda0daad2b1fd4d23bddf90aed8dc9dc70acd1`).
The source's trimmed ccusage 20.0.26 sample is copied verbatim into testdata.

| Source test | Go test |
| --- | --- |
| args_use_compact_dates | TestSourceArgsUseCompactDates |
| parse_daily_flattens_model_breakdowns | TestSourceParseDailyFlattensModelBreakdowns |
| diff_lines_models_up_and_flags_untracked_ones | TestSourceCompareLinesModelsAndFlagsUntracked |

`ParseDaily` accepts JSON bytes as the Go representation of source `Value`;
`Compare` mirrors `diff`. Numeric key selection preserves first-key presence,
while cost/date/model aliases use the source's first successfully typed value.
Numbers pass through the shared pinned Serde parser/normalizer, retaining exact
u64 counters, saturating float-to-u64 casts, negative handling and source f64
rounding. Counter addition wraps as the pinned production release does; Rust
debug overflow panics are not modeled as a production API restriction. UTF-8
byte-boundary date truncation, provider inference, first-seen provider choice,
descending totals/model tie-breaks and day ordering are covered.

Local DTOs use shared Serde schemas for required/default/nullable fields and
shared `MarshalFloat64` for the pinned serializer, including integral `.0`,
exponent thresholds, negative zero and nonfinite-to-null output. Empty check
rows/daily serialize as arrays and absent optional error remains null. Parent
packages may alias these leaf types without introducing an import cycle.

`Args` preserves the exact unversioned source argv. `FindNPX` checks daemon PATH
then `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin`; as in source, discovery
requires a regular file, not executable permission. Symlink-sensitive parent
components are preserved. `Run` is explicit opt-in: no process runs at import or
discovery time. It prepends the executable's parent to PATH, supplies null stdin,
captures stdout/stderr, validates output as source JSON Value, and reports the
last five stderr lines in reverse order using Rust's lossy UTF-8 boundaries.

The production timeout is 120 seconds. Caller cancellation and timeout close
owned pipes and join process wait and capture workers before returning. Tested
Unix platforms own a process group, including the case where the original shell
exits while a child retains output descriptors. Other-platform fallback kills
the direct child and closes capture; descendant-tree parity there is unverified.
Tests execute only private shell fixtures and `/bin/sleep`, never actual npx,
ccusage downloads, user transcripts or user profiles.

Additional regressions cover null/alias precedence, u64 bounds, source f64
rounding and exponent serialization, Unicode, invalid JSON, directory
versus file discovery, symlink parent traversal, inherited pipes, timeout,
cancellation, stderr tails and signal names. Initial missing APIs were observed
RED before implementation. Semantic REDs were also observed for symlink parent
cleaning, Go's float serializer and SIGUSR1 display before their fixes.

Final focused verification:

```sh
GOMAXPROCS=2 dev/go test -p 2 -race ./internal/usage/ccusage ./internal/usage/budgetdedup
```

PASS: ccusage **2.000s** (13 tests); budgetdedup cached, with its earlier
noncached PASS **1.234s**. This verifies these leaves, not the parent usage
engine, HTTP activation or complete application.
