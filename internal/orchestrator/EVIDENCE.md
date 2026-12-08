# Orchestrator scoped implementation evidence

Source is read only. `PLAN.md` and `testdata/source-inventory.json` preceded implementation. All31 source obligations remain pending exact assertion review; `testdata/source-test-map.json` records coverage candidates for26 live tests. Five isolated E2E sentinel fixture tests are explicitly unported. These static counts are not a passing full parity claim.

## Actual private execution

Only the test binary reexecuting as a fixture, `/bin/stty`, `/bin/sh`, a private nonexistent executable and native sandbox-exec were launched. All fixture transcripts/cwds/scratch are private Go temporary directories. No installed Claude/Codex CLI, user profile, commercial endpoint or original application was used.

Actual tests-first observations:

| Scope | RED | Focused GREEN |
|---|---|---|
| command/reply | undefined SanitizePaste/TurnArgs/ReplyTail |0.231s |
| fresh PTY | undefined Runner/NewRunner/RunnerOptions |2.625s |
| action extraction/validation | undefined Context/Action/ParsePlan/ValidatePlan |0.243s (wire differential remains RED) |
| source Upstream error classification | actual terminal API error was plain errorString |0.308s |
| untrusted confinement/fence/scratch | missing APIs |7.028s (cleanup-only backoff subsequently shortened in test) |
| pure planner prompt/executor | undefined BuildPlanPrompt/Execute |0.247s |
| shared transcript compatibility helpers | missing functions |0.234s |
| actual planner optimize/fallback | undefined NewOrchestrator |0.652s |
| non-Claude exec helper | missing helpers; then actual Rust exit-status spelling mismatch |0.296s |
| closed untrusted admission | actual scratch parent created after Close |0.249s |

Real PTY acceptance additionally covers append progress and repaint progress resetting stalls; one-hour production backstop with shortened private test clock; three fresh attempt IDs; terminal API error stops after one attempt; last transcript on exit; no-result exit; startup/poll cancellation; concurrent turns; Close cancellation and child reaping. Added private128KiB blocked-prompt responsiveness, symlink canonical cwd with silent startup, and pinned sibling rejection passed1.050s initially.

The first progress fixture incorrectly rewrote a growing transcript; fixing it to append preserved source cursor semantics. Race instrumentation's default one-second exit delay was disabled only inside the private reexec fixture with `GORACE=atexit_sleep_ms=0`; race detection remains enabled. A later race run exposed a60ms silent-startup test deadline firing before the instrumented fixture configured raw terminal mode. Its private startup deadline is now1s; production20s is independently asserted. These were fixture corrections, not production timing changes.

## Race checkpoints and current limits

The exact command is `GOMAXPROCS=2 dev/go test -p 2 -race ./internal/orchestrator ./internal/transcript -count=1`.

- Before pure planner/utility additions: orchestrator6.547s, transcript3.127s, exit0.
- With planner/untrusted/helpers:14.777s /3.109s, exit0.
- With non-Claude exec helper:15.190s /3.181s, exit0.
- After extra source lifecycle coverage:18.304s /3.042s, exit1 on the silent-startup fixture described above. Do not treat an earlier passing checkpoint as the final current full gate.

Source behavior preserved by local `ReplyTail` differs intentionally from managed `transcript.ClaudeTail`: strict UTF-8 for partial records, Rust-lossy complete lines and shrink-only reset, including same-size inode replacement quirk. Shared `transcript.LossyUTF8` is a new-file export over existing decoder only. All native event interpretation remains shared ClaudeScanState.

## Actual Rust wire oracle, currently RED

Coordinator built the pure existing-target oracle from exact source wire declarations, with no original application dependencies or execution. `internal/serdejson/testdata/oracle/src/bin/orchestrator.rs` and adjacent provenance record full source SHA256, copied byte range and bin SHA. Source declarations were verified byte-identical by the coordinator. There are272 retained vectors in `testdata/oracle-input.jsonl`; actual outputs in `testdata/oracle-output.jsonl`, SHA256 `20589e0260acbb86b8f5a2172ebe02ca5fc1e9d204b9f44bc26700b0ad84d8a9`.

`GOMAXPROCS=2 dev/go test -p 2 ./internal/orchestrator -run '^TestSourceOrchestratorWireOracle$' -count=1` observed198 mismatches. The current retained differential is deliberately failing while the shared owner adds proper Content extraction: variant identifier type errors retain token coordinates, buffered payload errors have zero coordinates, tagged positional sequences are accepted, and request defaults/types/duplicates must be strict. No local scanner/formatter clone or fixture-derived fake success is permitted. Exact HTTP wire parity remains unfinished until the complete differential passes.

Root owns plugin ClaudeRunner composition and real HTTP authorization/lease integration, planner route scoping/trust/revalidation, whole application build/E2E, native distribution and commercial CLI compatibility. Managed agentrun result-file completion, oracle, recovery and resume belong to its separate concrete manager-backed service. This package's fresh PTY implementation does not claim those obligations.

## Subsequent wire and native checkpoints

The initial272-vector RED was resolved through shared ParseContent, VariantIdentifier with the source variant list, default-slot sequence length and singular labels. Root approved only narrow static Action entry-label adjustments on returned shared errors, retaining their category/path/coordinates. The complete272-vector differential passed0.259s, exit0. Schema.StrictUnknown then restored encounter-order strict Content validation without changing ordinary IgnoredAny behavior.

Coordinator ran78 additional vectors using the same exact source bin, producing `testdata/oracle-extra-output.jsonl`, SHA256 `0d8f25e169bc2e93176c58d45a793e020d7530591ff71de0e893775142d0a88a`. The retained extra differential currently fails30 cases: two extra-sequence singular labels and28 root/nested array extraction errors. Root vector null/bool/map errors and nested Action path/coordinate propagation require a shared typed root-array/custom-field seam; existing Field.Validate would flatten typed error metadata. All additional capture-order cases match. Do not claim the current entire package gate is green while this retained differential fails.

The silent-startup race regression passed2.465s after its fixture deadline correction. Cancellation during a genuinely blocked large prompt write passed under race1.644s and verified no retry and a reaped child. Actual Untrusted PTY success through the unchanged native sandbox policy passed under race1.618s: fixture HOME/state is private and uses `.claude/projects`, the source policy's allowed state subtree. An earlier fixture incorrectly wrote to an unrelated TMP root while fake HOME was itself inside TMP; the source policy correctly removed that broad ancestor grant. No writable-root exception or sandbox weakening was introduced. Scratch cleanup and child exit are asserted after the real reply.

## Stable current checkpoint

All350 actual Rust wire vectors now pass, including extra nested errors and encounter order. Shared typed prefix/custom extraction preserves root sequence rejection, source identifier paths/relative token coordinates, buffered payload next-byte anchors and source sequence singular labels. ParsePlan uses shared Error.Plain() for the source's plain Serde error format; its exact actual-oracle regression passed0.224s.

Final command on the current implementation:

```
GOMAXPROCS=2 dev/go test -p 2 -race ./internal/orchestrator ./internal/transcript -count=1
```

Exit0: orchestrator12.333s, transcript3.101s. This includes the full350-vector differential, native private full/untrusted PTY, actual two-turn optimizer/planner, blocked large prompt and canceled blocked writer, source production constants, pinned transcript/canonical cwd, retries/stall/backstop/cancellation/reaping/Close, source file append matrix, pure action validation and ordered executor, safe scratch/fence, and non-Claude exec helper.

All source file hashes were verified unchanged. The31 original source test obligations remain pending exact assertion-by-assertion review; the map has26 live coverage candidates and5 isolated E2E fixture gaps. Passing350 synthetic wire vectors is a measured boundary, not proof of all possible payloads or a completed daemon/UI feature.

Gateway composition note: a future HTTP host should call a direct typed prefix/schema parser on original raw bytes if preserving early type-error versus later malformed-syntax precedence. Go encoding/json prevalidates whole documents before UnmarshalJSON, so that front end alone cannot preserve every streaming error priority or original leading-whitespace coordinate. Current350 vectors are syntactically valid JSON (with strict Content surrogate/range/order failures); they do not claim this additional malformed whole-document boundary. No HTTP route has been registered by this worker.

## Raw-boundary and exact-case closure

Narrow exported raw parsers are physical: ParseAction, ParseActionPlan, ParseOrchestrateRequest and ParseExecutePlanRequest. They enter existing shared typed/prefix schemas on original bytes, preserving streaming error priority before encoding/json can prevalidate the entire document. Tests first failed with the missing exports, then passed0.242s. Coordinator captured40 additional actual Rust raw vectors (malformed later syntax, reversed capture order, original leading-whitespace positions, trailing tokens), output SHA256 `30be4a5d12a290fa6b37c9383715b6e710f34442d29b7d644e1b7bf3afe73306`. All390 retained source wire vectors passed0.260s. The oracle adapter preserves its original distinction between root visitor path `.` and the empty path from the subsequent de.end() check.

All31 original source cases now have exact source assertion anchors. All92 static assertion-macro lines have concrete Go references, and31 source cases passed. The completed process recorded91 unique successful source assertion lines; `lib.rs:671` is the sole inactive original platform alternative (unsupported Seatbelt), explicitly retained for an unsupported-host lane. Dynamic file-split and tool loops evaluate some predicates many times;92 is not an expanded assertion count.

The five previously pending isolated E2E cases were feasible through genuine private fixture PTYs. Coordinator captured15 exact original pure canned_reply inputs/outputs, output SHA256 `39a106e41e9891bccc9cfafd83593ad3cb657288139caaec74532396913af099`. All19 original predicate conditions pass after source replies cross the real PTY/transcript path; focused gate1.119s. Unknown fixture requests fail rather than receive generic OK (actual failure/retry gate0.424s). This is a test-only exact-request corpus, not a production canned agent branch. Artifact publishers, old daemon/app execution and user profiles were not invoked.

Final current command, with full structured events and successful predicate proof retained:

```
OTTO_ORCHESTRATOR_ASSERTION_PROOF=/Users/otto-dev/claude_ade_new/internal/orchestrator/testdata/source-assertion-proof.json GOMAXPROCS=2 dev/go test -p 2 -race -json ./internal/orchestrator ./internal/transcript -count=1
```

Exit0: orchestrator16.831s, transcript3.128s. `SOURCE_PARITY.md`, `testdata/source-assertion-map.json`, `source-assertion-proof.json` and `final-race-events.jsonl` record exact31/92 anchors, actual execution counts, all case-pass events, hashes and explicit missing references. Original source and all four captured source output hashes were verified unchanged. Documentation and mapping metadata updates followed the gate; Go source did not change afterwards.

Remaining references are feature integration boundaries: coordinator daemon authorization/trust/context/real host effects; live isolated-E2E boot and full browser/device suites; source write_vault_artifacts/publish_vault_artifact runtime adapter (not among31 source tests); real unsupported-host branch execution; commercial CLI/profile compatibility. These are not concealed by the scoped31-case proof.
