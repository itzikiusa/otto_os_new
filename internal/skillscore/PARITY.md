# Eval Lab score math

Direct pure port of pinned `crates/otto-core/src/eval_score.rs`, reference
`1f2ef5417569cd885d4768c34f10deca770c4b6d`. Signal/Diff/Human/EvalScore,
ScoreWeights and PromoteGate DTOs are borrowed from actual shared skillmodel.
No execution, database, network, proof-assembly, provider or serialization engine
exists in this package. Source scoring numbers are f64, not f32; the shared
model owns both serializers and its source default weights.

API: SignalFromCmd; SignalScore; DiffScore; HumanScore; ComputeComposite taking
*skillmodel.EvalScore; PromoteGate taking optional *float64 best score. Public
return models are the corresponding shared types. ComputeComposite requires the
same valid score reference as the source Rust borrowed reference; it does not
invent nil-as-zero behavior. HumanScore owns a copied optional raw rating, caps
only the calculated score, and preserves note/rater text unchanged.

Source weighted arithmetic order is tests→lint→diff→review→human. Only ran
signals with weight>0 participate. Nonpositive and NaN weights are excluded;
NaN scored signals and overflow results retain source IEEE behavior. Explicit
product rounding prevents Go's permitted multiply/add contraction. Clamp uses
ordered comparisons, preserving negative zero and NaN payloads as source
f64::clamp does. Promotion requires a present best score even for a negative
threshold, and proof statuses are the exact case-sensitive passed/waived strings.
Reasons retain score-before-proof ordering, source missing-proof label and
nearest/even zero-decimal diagnostic text, including inf/-inf. Success reasons
are an allocated empty slice (source empty Vec); the function does not serialize
those DTOs or duplicate shared serdejson logic.

All eleven original source test groups and assertion-macro sites are mapped in
source-provenance.json with byte ranges and SHA256s; every original predicate is
retained in score_test.go. Extra tests cover all command ran/success branches,
full raw fields/u32/u8 limits, missing/rating0/over5 and optional ownership,
weights/NaN/infinities/signed-zero, exact binary cancellation, exact ordered
reasons, threshold equality and diagnostic ties. These are source/code-grounded
private pure Go assertions, not a newly executed Rust differential oracle.

Tests first: observed missing scorer API RED, then staged private race PASS1.232s.
No source mutation, Rust build/cache, provider/native/external command, network or
user profile access occurred. Runtime/proof/HTTP integration belongs to its
assigned owner; independent assertion review is a separate gate.

Normal physical combined race passed scorer1.128s/model1.129s/serdejson1.271s. Separate production-only `dev/go build -p 2 ./internal/skillscore` exited0 (GOMAXPROCS=2).
