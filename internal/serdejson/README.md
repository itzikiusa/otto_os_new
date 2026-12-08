# Serde compatibility scope

This package is a pure parser/schema boundary with no HTTP, daemon, user-profile or secret-store dependency. `internal/httpjson` renders Axum request-body rejections and aliases the schema API; feature packages retain their source-specific schema/default/enum/scalar definitions.

## Observed verification

Coordinator ran the pinned offline Rust fixture oracle (build passed in 3.08 seconds), rebuilt the Go probe, and compared all **59 synthetic byte vectors** with **zero differences**. Category (Serde EOF maps to the same Axum rejection as syntax), exact error text, path, byte-based line/column, identity coverage and empty/missing/duplicate-report checks participate. Successful typed-value materialization is deliberately not compared: schema extraction returns field presence/raw data; callers materialize source defaults and domain values.

Coordinator also reported the complete shared race batch passing: serdejson **1.239s**, httpjson **1.246s**, authhttp **8.426s**, daemon **6.014s**, secrets **1.474s**. These are observed targeted suite times, not application build/resource acceptance measurements. The production-tag secrets lane remains a separate required coordinator check.

The Rust fixture pins Serde 1.0.229, serde_json 1.0.151 (preserve_order/raw_value) and serde_path_to_error 0.1.20. Source reference is `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d`; schemas derive from its contracts and core types. The original preserved baseline is unchanged. Eight initial differential mismatches were captured as exact regression assertions before production fixes; the coordinator observed all eight failing first.

The corrections preserve source behavior rather than modifying the comparator: invalid escapes precede previously buffered invalid UTF8; unexpected sequence/map type errors use the consumed-byte position; integer classification preserves u64/i64 versus f64, including negative zero and overflow; float diagnostics follow pinned zmij formatting rules. No source case was removed, no comparator difference was suppressed, and no test skip/retry was added to obtain agreement.

**This is exact agreement for the recorded 59 cases, not proof for all JSON inputs.** Extend the corpus and observe a failing regression before changing additional malformed-number, nested-schema, scalar, enum or Unicode behavior. Keep prior reports and their source/toolchain identities when generating new results.

## Current retained reports

These files are local generated evidence, not source-controlled golden replacements. Their hashes record this successful comparison before later work changes the files.

| Artifact | SHA256 |
| --- | --- |
| `reports/local/serde-vectors.jsonl` | `b4cf546d048609531c74201d3800e85613e12a698b71a69facb5261748e8d859` |
| `reports/local/serde-oracle.jsonl` | `31fc02da952780edd32fc969af43d5760e371aef6cc770568ae29c5149747e5c` |
| `reports/local/serde-go.jsonl` | `5da6fce892288a85420c6708ffff3fb4b31374ca91ea474ae3d6601186aa1990` |
| `reports/local/serde-differences.json` | `edcddaf728fe7e2d7e6327ad4350f7729db289dfa570dfb662c482d1af523526` |

## Public schema conventions

`Schema{Name, Fields}` uses ordered case-sensitive fields. `Required` governs missing map keys; `Nullable` models Option nullability; `Default` separately models `#[serde(default)]` for missing positional slots. Duplicate known struct fields fail, while unknown fields retain Serde IgnoredAny's iterative Unicode-tolerant behavior. Typed `Value` enforces its Unicode and recursion rules. `Struct`/`Array` share the streaming cursor so early nested typed failures precede later malformed input. `Int64` does not coerce floating-point lexemes. `Validate` runs immediately after a typed primitive, allowing custom chrono/scalar semantics without deferring the whole body. `ParseEnum` accepts both source unit-enum representations (string and one-member null map). `ParseStringMap` validates every typed key/value and preserves map duplicate-last-wins behavior.

The comparison tooling lives under `testdata/`: pinned Rust oracle, synthetic vector generator, Go probe and stdlib comparator. Only the coordinator builds/runs heavy tools. No tool here boots Otto or accesses a real profile, database, Keychain or mailbox.

The appended `Int32` and `Uint16` kinds preserve all pre-existing Kind numeric
identities. They reuse the existing source ParserNumber and unexpected-value
formatters, including early container rejection. All124 coordinator-captured
Rust1.99.0 direct/wrapped vectors under `testdata/narrow-integer-source.jsonl`
match acceptance and complete error/path/line/column (SHA256
`81ddd60c9084bede460a12da36613addd2c3a20876953c1f2843c3dbd3ed53c0`).
