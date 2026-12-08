#!/usr/bin/env python3
"""Read-only source inventory; run from destination root, no Rust build involved."""
import hashlib,json,pathlib,re
root=pathlib.Path('.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d')
engine={'cancel_flags_registered_before_staggered_spawns':'TestSourceCancelFlagsRegisteredBeforeStaggeredSpawns',
'concurrency_env_parses_with_a_floor_of_one':'TestSourceBudgetsAndConcurrency',
'spawned_reviewers_never_exceed_the_cap':'TestSourceSpawnedReviewersNeverExceedCap',
'render_diff_marks_omitted_files_and_reports_partial':'TestSourceRenderDiffMarksOmittedFilesAndReportsPartial',
'resolve_blocker_requires_a_pr_checkout':'TestSourceResolveBlockerRequiresPRCheckout',
'parse_draft_comments_survives_inverted_brackets':'TestSourceParseDraftSurvivesInvertedBracketsAndTypedFields',
'review_wait_budget_exceeds_agent_plus_summarizer':'TestSourceBudgetsAndConcurrency',
'diff_paths_cover_both_sides_and_skip_content_lines':'TestSourceDiffPathsBothSidesSkipContent',
'decided_comments_are_not_redrafted_by_a_summarizer_rerun':'TestSourceDecidedCommentsNotRedrafted',
'only_an_anchor_rejection_falls_back_to_a_general_comment':'TestSourceOnlyAnchorRejectionFallsBack',
'only_clean_runs_are_complete':'TestSourceOnlyCleanRunsComplete',
'blockers_are_counted_in_the_stored_vocabulary':'TestSourceSeverityVocabularyAndOrdering',
'rank_orders_highest_first':'TestSourceSeverityVocabularyAndOrdering',
'empty_skill_returns_agent_prompt_unchanged':'TestSourceLensPromptCases',
'names_lens_permits_it_and_forbids_substitution':'TestSourceLensPromptCases',
'blank_lens_name_still_forbids_substitution':'TestSourceLensPromptCases',
'effective_review_mode_tags_stored_vs_default':'TestSourceModeAndFanOutAssertions',
'orchestrator_mode_expands_one_run_per_provider':'TestSourceExpansionModesAndModels',
'orchestrator_prompt_lists_every_lens_and_per_lens_paths':'TestSourceOriginalOrchestratorAssertions',
'orchestrator_prompt_inlines_a_resolved_lens_method':'TestSourceOriginalOrchestratorAssertions',
'checks_lens_is_not_read_only_in_orchestrator_prompt':'TestSourceOriginalOrchestratorAssertions',
'orchestrator_budget_scales_with_lenses_and_caps':'TestSourceOriginalOrchestratorAssertions',
'fan_out_is_default_and_unchanged':'TestSourceModeAndFanOutAssertions',
'untracked_omission_marker_matches_the_partial_diff_marker':'TestSourceUntrackedOmissionMarkerMatches',
'otto_dir_is_excluded_once_in_main_and_linked_worktrees':'TestSourceOttoDirExcludedOnceMainAndLinked',
'exclude_keeps_the_users_bytes_and_only_appends':'TestSourceExcludeKeepsUserBytesOnlyAppends',
}
fallback={'empty_batches_yield_empty_array':'TestSourceFallbackEmptyRankAndLocationStable','duplicates_across_agents_collapse_with_agreement':'TestSourceFallbackDedupRanksAndNeverTruncates','rank_is_severity_then_agreement_then_location_and_stable':'TestSourceFallbackEmptyRankAndLocationStable','never_truncates_however_many_findings':'TestSourceFallbackDedupRanksAndNeverTruncates'}
repo={'run_context_round_trips_and_upserts':'TestSourceReviewRunContextRoundTripsAndArtifactsCleanup','review_heads_skip_comments_and_scope_to_the_workspace':'TestSourceReviewHeadsWorkspaceAndLatest','an_agent_retry_is_claimed_once':'TestSourceReviewRetryClaimsExcludeEachOther','boot_sweep_settles_orphaned_agents_of_settled_reviews':'TestSourceReviewBootSweepsAndCancellation','set_agent_at_updates_one_row_without_clobbering_siblings':'TestSourceOriginalAtomicAgentSessionAssertions','set_status_cancelled_round_trips':'TestSourceReviewBootSweepsAndCancellation','edit_unposted_comment_respects_state_guards':'TestSourceReviewCommentEditAndPostGuards','try_begin_rerun_is_exclusive':'TestSourceReviewRetryClaimsExcludeEachOther','reviewer_and_summarizer_retry_claims_exclude_each_other':'TestSourceReviewRetryClaimsExcludeEachOther','comment_post_claim_is_exclusive_and_releasable':'TestSourceReviewCommentEditAndPostGuards','summarizer_completion_cannot_overwrite_cancelled_review':'TestSourceReviewBootSweepsAndCancellation','agent_prompts_and_diff_round_trip_and_cleanup':'TestSourceReviewRunContextRoundTripsAndArtifactsCleanup','summary_fallback_derives_from_agents_json':'TestSourceReviewAgentConcurrentUpdatesAndFallback','review_agents_matches_the_full_row':'TestSourceOriginalAtomicAgentSessionAssertions'}
session={
'parse_findings_is_lenient_per_element':'TestSourceParseFindingsLenientPerElement',
'user_record_after_scans_only_past_the_offset':'TestSourceUserRecordScansPastOffset',
'late_lens_files_are_merged_and_unfinished_lenses_named':'TestSourcePerLensFilesAreIsolatedAndMerged',
'review_session_meta_is_confined_without_project_settings':'TestSourceSessionMetaSkillsPathsAndPrompt',
'findings_path_unique_per_agent':'TestSourceSessionMetaSkillsPathsAndPrompt',
'augment_prompt_includes_path_and_base':'TestSourceSessionMetaSkillsPathsAndPrompt',
'review_skills_extra_dirs_is_claude_only':'TestSourceSessionMetaSkillsPathsAndPrompt',
'stopped_agent_note_matches_stop_endpoint_wording':'TestSourceSiblingCoverageAndStopNotes',
'empty_array_is_a_complete_turn_but_garbage_is_not':'TestSourceParseFindingsCompletionAndFences',
'lens_covered_only_by_a_finished_sibling_of_the_same_lens':'TestSourceSiblingCoverageAndStopNotes',
'stuck_note_reports_the_real_window':'TestSourceSiblingCoverageAndStopNotes',
'parse_findings_tolerates_fences_prose_and_garbage':'TestSourceParseFindingsCompletionAndFences',
'parse_findings_accepts_skill_style_keys':'TestSourceParseFindingSkillStyleAndCanonicalKeys',
'parse_findings_prefers_canonical_keys_and_maps_severities':'TestSourceParseFindingSkillStyleAndCanonicalKeys',
'parse_findings_keeps_lens_and_slug_is_sanitised':'TestSourceParseFindingLensAndSanitizer',
'per_lens_files_glob_deleted_per_attempt':'TestSourcePerLensFilesAreIsolatedAndMerged',
'lens_covered_by_ignores_orchestrator_rows':'TestSourceSiblingCoverageAndStopNotes',
'review_done_suspends_reviewer_sessions':'TestSourceSiblingCoverageAndStopNotes',
}
summarizer={
'publishes_pending_sessions_and_cleans_up_for_every_provider':'TestSourceSummarizerPublishesAndStopsEachProvider',
'timeout_cancel_and_errors_release_the_published_session':'TestSourceSummarizerCancelTimeoutAndErrorsReleasePublishedSession',
'retry_results_are_isolated_and_partial_json_is_not_complete':'TestSourceSummarizerArtifactsIsolatedAndStrictCompletion',
}
worktree={'sha_matches_full_and_abbreviated_heads_only':'TestSourceSHAFullAndAbbreviatedHeadsOnly','fork_pr_from_main_checks_out_the_head_sha_not_origin_main':'TestSourceRuntimeForkMainChecksOutPRHead','teardown_deletes_the_fetched_pr_review_ref':'TestSourceRuntimeWorktreeTeardownDeletesOwnedPRRef'}
files=[('crates/otto-review/src/'+n+'.rs',m) for n,m in [('engine',engine),('fallback',fallback),('session',session),('summarizer',summarizer),('worktree',worktree)]]+[('crates/otto-state/src/reviews.rs',repo),('crates/otto-server/tests/unit/review_adoption.rs',{'only_complete_or_running_reviews_are_adopted':'TestSourceOnlyCompleteOrRunningBranchReviewsAdoptable'})]
result={'source_revision':'1f2ef5417569cd885d4768c34f10deca770c4b6d','scope':'pure core, SQLite, and source session/runtime assertions; native runtime test targets require root execution; daemon mounted with separately recorded private root gate','sources':[]}
for rel,mapping in files:
 p=root/rel;s=p.read_text();cases=[]
 for match in re.finditer(r'#\[(?:tokio::)?test(?:\([^\]]*\))?\]\s*(?:async\s+)?fn\s+(\w+)',s):
  name=match.group(1);target=mapping.get(name);cases.append({'source_case':name,'line':s.count('\n',0,match.start())+1,'go_test':target,'status':'mapped_assertions' if target else 'pending_runtime' if name=='cancel_flags_registered_before_staggered_spawns' or '/session.' in rel or '/summarizer.' in rel or '/worktree.' in rel else 'pending'})
 result['sources'].append({'path':rel,'sha256':hashlib.sha256(p.read_bytes()).hexdigest(),'cases':cases})
launch_path = 'crates/otto-server/src/review_launch.rs'
result['additional_runtime_sources']=[{'path':launch_path,'sha256':hashlib.sha256((root/launch_path).read_bytes()).hexdigest(),'scope':'branch_sized launch; caller workflow checkpoint and Run authority stay at their own actual services'}]
pathlib.Path('internal/review/testdata/source-cases.json').write_text(json.dumps(result,indent=2)+'\n')
for source in result['sources']:
 print(source['path'],len(source['cases']),sum(v['go_test'] is not None for v in source['cases']))
