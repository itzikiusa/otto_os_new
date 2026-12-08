# Source form component decoder

`DecodeComponent(string) string` implements one form_urlencoded component pass:
plus to space, exactly two hexadecimal bytes per valid percent escape, invalid
escapes preserved, then existing `rustutf8.Lossy`. No struct/query schema, key
policy, network or process behavior is added. Improve is the first consumer;
existing HTTP package decoders remain unchanged.

Eleven source-informed synthetic vectors cover mixed valid/invalid escapes,
`%+1`, final percent fragments, plus/encoded-plus, null bytes, percent-once
behavior and invalid UTF8 grouping. These are not Rust-oracle execution claims.
Undefined API RED: `/tmp/otto-sourceform-api-red.log`. Promoted scoped race
PASS1.234s: `/tmp/otto-sourceform-promoted-green.log`; later combined gate1.130s.
The source form_urlencoded contract is also visible in the pinned Rust HTTP
Query consumers. A separate read-only proofhttp `%+1` lead is deliberately left
for its owner; this extraction does not certify or alter that caller.

## Encounter-ordered pairs

`Pairs(string) []Pair` is an additive schema-free observer for the bundled-skills
HTTP family. It ignores empty ampersand segments, splits once at equals, keeps
unknown keys and duplicate encounter order, and calls the same unchanged
`DecodeComponent` for each key/value. It does not impose a size/field cap, reject
semicolons, or decide typed duplicate/boolean errors. The old Library decoder
now forwards to this existing component implementation; its assertions remain.

The new pairs API had an observed undefined-API RED, then its two additional
form vectors plus the unchanged component corpus and full Library leaf passed
race in1.225/1.916 seconds. Latest combined leaf receipt is
`/tmp/otto-bundled-library-full-scoped-race.log` (sourceform1.224s). These source
informed vectors do not claim a new Rust oracle execution. Existing component
production code was not rewritten or duplicated.
