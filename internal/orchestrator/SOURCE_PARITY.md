# Source case and assertion parity

Current scoped race passed all **31 source cases** and all **390 actual Rust wire vectors**. Every one of **92 source assertion-macro lines** has a concrete Go assertion reference; **91 executed successfully** on this supported macOS host. The sole inactive line is `lib.rs:671`, the original unsupported-Seatbelt alternative. Dynamic loops execute several predicates repeatedly; counts are source lines, not expanded assertion totals.

The retained JSON map and assertion-hit proof distinguish test-case verification from complete runtime/browser integration. No original source file changed.

| Source case | Go test/subtest | Macro lines | Scope |
|---|---|---:|---|
| `claude_pty.rs:691 sanitize_paste_drops_an_embedded_paste_end_and_controls` | `TestSourceCasesTranscript/sanitize_paste_drops_an_embedded_paste_end_and_controls` | 5 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:707 prompt_write_does_not_park_the_runtime` | `TestRealRunnerLargePromptDoesNotParkOtherWork` | 1 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:745 encodes_every_non_alphanumeric_as_dash` | `TestSourceCaseSessionPathEncoder` | 2 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:758 reply_tail_matches_the_whole_file_scan_at_every_split` | `TestSourceReplyEveryFileSplit` | 9 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:829 end_turn_text_is_returned` | `TestSourceCasesTranscript/end_turn_text_is_returned` | 1 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:845 mid_turn_entries_do_not_complete_the_turn` | `TestSourceCasesTranscript/mid_turn_entries_do_not_complete_the_turn` | 2 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:859 last_end_turn_wins_and_partial_lines_are_skipped` | `TestSourceCasesTranscript/last_end_turn_wins_and_partial_lines_are_skipped` | 1 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:872 completed_turn_count_baselines_resumed_transcripts` | `TestSourceCasesTranscript/completed_turn_count_baselines_resumed_transcripts` | 3 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:881 sidechain_lines_never_count` | `TestSourceCasesTranscript/sidechain_lines_never_count` | 2 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:892 last_user_text_returns_typed_prompt_and_skips_tool_results` | `TestSourceCasesTranscript/last_user_text_returns_typed_prompt_and_skips_tool_results` | 7 | source-predicates-on-owned-fixtures |
| `claude_pty.rs:928 transcript_api_error_is_detected` | `TestSourceCasesTranscript/transcript_api_error_is_detected` | 2 | source-predicates-on-owned-fixtures |
| `e2e_stub.rs:311 routes_by_sentinel` | `TestSourceCaseRoutesBySentinel` | 7 | private-source-corpus-through-real-PTY |
| `e2e_stub.rs:330 design_assist_reply_follows_the_named_file` | `TestSourceCaseDesignAssistNamedFile` | 4 | private-source-corpus-through-real-PTY |
| `e2e_stub.rs:342 spawn_plan_picks_named_custom_provider_from_enum` | `TestSourceCaseSpawnPlanCustomProvider` | 3 | private-source-corpus-through-real-PTY |
| `e2e_stub.rs:355 canvas_reply_is_format_aware` | `TestSourceCaseCanvasFormatAware` | 3 | private-source-corpus-through-real-PTY |
| `e2e_stub.rs:364 canvas_reply_d2_mode` | `TestSourceCaseCanvasD2` | 2 | private-source-corpus-through-real-PTY |
| `lib.rs:507 plan_prompt_enum_includes_custom_providers` | `TestSourceCasesPlanner/plan_prompt_enum_includes_custom_providers` | 2 | source-predicates-on-owned-fixtures |
| `lib.rs:520 plan_prompt_enum_falls_back_when_empty` | `TestSourceCasesPlanner/plan_prompt_enum_falls_back_when_empty` | 1 | source-predicates-on-owned-fixtures |
| `lib.rs:527 allowed_providers_uses_registry_then_fallback` | `TestSourceCasesPlanner/allowed_providers_uses_registry_then_fallback` | 2 | source-predicates-on-owned-fixtures |
| `lib.rs:546 prompt_follows_an_end_of_options_marker` | `TestSourceCasesCLIExec/prompt_follows_an_end_of_options_marker` | 1 | source-predicates-on-owned-fixtures |
| `lib.rs:563 flag_prompt_is_inlined_after_the_options` | `TestSourceCasesCLIExec/flag_prompt_is_inlined_after_the_options` | 1 | source-predicates-on-owned-fixtures |
| `lib.rs:645 untrusted_turn_has_no_tools_and_no_mcp` | `TestSourceCasesUntrusted/untrusted_turn_has_no_tools_and_no_mcp` | 5 | source-predicates-on-owned-fixtures |
| `lib.rs:660 untrusted_spawn_is_seatbelt_wrapped_where_supported` | `TestSourceCasesUntrusted/untrusted_spawn_is_seatbelt_wrapped_where_supported` | 4 | source-predicates-on-owned-fixtures |
| `lib.rs:678 scratch_dir_is_removed_on_drop` | `TestSourceCasesUntrusted/scratch_dir_is_removed_on_drop` | 2 | source-predicates-on-owned-fixtures |
| `lib.rs:687 fence_wraps_text_with_an_unguessable_tag` | `TestSourceCasesUntrusted/fence_wraps_text_with_an_unguessable_tag` | 3 | source-predicates-on-owned-fixtures |
| `parse.rs:232 valid_array_parses_and_validates` | `TestSourceCasesParse/valid_array_parses_and_validates` | 1 | source-predicates-on-owned-fixtures |
| `parse.rs:245 array_embedded_in_prose_is_found` | `TestSourceCasesParse/array_embedded_in_prose_is_found` | 2 | source-predicates-on-owned-fixtures |
| `parse.rs:262 stray_arrays_before_the_plan_are_skipped` | `TestSourceCasesParse/stray_arrays_before_the_plan_are_skipped` | 5 | source-predicates-on-owned-fixtures |
| `parse.rs:285 malformed_json_is_an_error` | `TestSourceCasesParse/malformed_json_is_an_error` | 1 | source-predicates-on-owned-fixtures |
| `parse.rs:292 unknown_action_is_an_error` | `TestSourceCasesParse/unknown_action_is_an_error` | 1 | source-predicates-on-owned-fixtures |
| `parse.rs:299 validation_rejects_bad_refs_counts_and_providers` | `TestSourceCasesParse/validation_rejects_bad_refs_counts_and_providers` | 7 | source-predicates-on-owned-fixtures |

## Retained evidence

- `testdata/source-assertion-map.json`: all source/Go anchors, per-line successful evaluations, code hashes, explicit missing execution/integration references.
- `testdata/source-assertion-proof.json`: actual successful predicate hit counts from the completed Go test process.
- `testdata/final-race-events.jsonl`: complete structured Go test events, exit0; orchestrator16.831s and transcript3.128s.
- `testdata/oracle-{input,output}.jsonl`, `oracle-extra-*`, `oracle-raw-*`:390 actual source vectors, values/errors/categories/paths/coordinates; source-declaration provenance retained.
- `testdata/e2e-{input,output}.jsonl`:15 exact original E2E prompts and actual pure-source replies, executed through the private real PTY fixture for all19 predicates from the five source cases. Unknown fixture requests fail; there is no runtime canned success branch.

## Explicit remaining references

- Coordinator daemon route composition, workspace Editor/auth/trust/session scoping and real plugin ClaudeRunner integration.
- Original source live isolated-E2E boot routing and full browser/device suites; the five cases here use a private actual PTY fixture only.
- Source e2e_stub::write_vault_artifacts/publish_vault_artifact runtime adapter remains unported in this scope and is not covered by the31 source tests.
- Unsupported-Seatbelt branch still requires actual unsupported-host/Linux verification; commercial CLI/profile compatibility was outside scope.

## Raw HTTP entry points

`ParseAction`, `ParseActionPlan`, `ParseOrchestrateRequest` and `ParseExecutePlanRequest` accept original bytes and return the typed value plus `*serdejson.Error`. HTTP composition must call these before encoding/json whole-document prevalidation. Forty retained raw vectors verify earlier type errors against later malformed syntax, source capture ordering, original leading-whitespace coordinates and trailing-token rejection. The UnmarshalJSON compatibility methods delegate to these parsers, but a caller entering through encoding/json still inherits that library’s initial syntax pass.
