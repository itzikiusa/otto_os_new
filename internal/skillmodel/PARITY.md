# Skills source model boundary

Source: pinned `.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d` core `domain.rs`, API `skills_eval.rs` and `context.rs`, plus the source repository summary/input DTOs. `model.go` retains those concrete field types, optionality, declared JSON names and source `serde(default)` values. DateTime fields use the existing lossless Chrono type; source string timestamps remain strings.

Typed decoding uses the existing shared Serde schemas for required fields, duplicate keys, numeric bounds and unknown-field handling. JSON Value fields use the shared ordered materializer. Direct typed serialization keeps declared field order, empty vectors, typed floating values and source formatting. The shared f32 formatter has a separate exponent range from f64 and does not widen to a Value.

Initial private gate: missing API failures followed by promoted race `serdejson 1.384s / skillmodel 1.243s / skillrepo 2.585s`; daemon production build passed. These model cases cover required/default fields, duplicate/null rejection, full u32 iteration range, empty-vector serialization and direct float kinds. They are not a complete source DTO diagnostic oracle. New numeric pointer/direct-integer cases have separately retained REDs and are being repaired before the next publication.
