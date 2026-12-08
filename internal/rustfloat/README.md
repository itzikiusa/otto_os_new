# Rust f64 string parsing

`Parse(string) (float64, bool)` mirrors `str::parse::<f64>`; it never trims.
It accepts decimal forms, case-insensitive inf/infinity/NaN, signed canonical
quiet NaNs, and successful overflow/underflow to infinity/zero. It rejects
hexadecimal floats, underscores and surrounding whitespace. Callers preserve
their own source trimming and nonfinite-value policy.

This is not a JSON number decoder. JSON fields continue through the shared
Serde parser/NormalizeNumber rules, including its source ParserNumber choice.

`testdata/rust-f64-parse.json` is the coordinator's actual rustc 1.99.0 oracle:
28 inputs, exact result bits or rejection, source and SHA-256 provenance.
The package and initial Kubernetes monitor consumer passed scoped race tests
(1.238 s and 1.404 s). Kubernetes CPU quantity adoption followed a separate
observed RED: reciprocal multiplication returned33 for
`32499.999999999996u`, while source division before rounding yields32.

`Max(a,b)` is the shared current-source Rust maximum operation. It selects the
finite operand when only one is NaN; when both are NaN it selects and quiets
the first operand's sign/payload. Mixed signed zeros produce positive zero.
The coordinator's Rust1.99.0 oracle covers all256 ordered pairs of16 raw-bit
values, including signed quiet/signaling NaNs and payloads. Tests retain every
row from `../serdejson/testdata/rustfloat-max-source.jsonl` (SHA256
`55515caa72b9edb36f6019a32cf6200394d76fab9fdcb9dd64d00d8f60c686de`).
Rust `clamp` has different NaN/signed-zero behavior and must not be replaced
with a composition of max/min. Brokers tests check its separate fixed-bound
operation against actual source values.
