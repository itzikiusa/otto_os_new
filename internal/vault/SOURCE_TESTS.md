# Vault source assertion inventory

Pinned source: `1f2ef5417569cd885d4768c34f10deca770c4b6d`. Every assertion below starts **pending** until a mapped Go test passes. Counts represent source tests, not migrated coverage. Checked entries map source behavior to passing private Go assertions; this author-maintained ledger is not an independent assertion-by-assertion review. Unchecked entries may have related implementation/tests but retain their unresolved original assertion mapping.

## src/durability_tests.rs (10)

- [ ] `generated_indexes_keep_recoverable_before_images` — source line 17; Go mapping pending.
- [ ] `empty_directories_survive_listing_rescan_and_engine_restart` — source line 38; Go mapping pending.
- [x] `scan_kick_during_walk_is_drained_without_another_event` — source line 85; `publication_test.go::TestSourcePausedScanCannotOverwriteAPIDeltaAndPendingKickIsDrained`; full focused race Vault27.052s.
- [x] `restart_backfills_missing_fts_without_changing_files` — source line 108; `engine_fts_test.go::TestSourceRestartBackfillsMissingFTSWithoutChangingFiles`; full focused race Vault27.052s.
- [x] `generated_indexes_refuse_edits_after_their_snapshot` — source line 137; `okf_test.go::TestSourceGeneratedIndexSnapshotHashRejectsConcurrentEdit`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `generated_indexes_leave_original_untouched_when_history_is_unwritable` — source line 160; `durability_test.go::TestSourceGeneratedIndexHistoryFailurePreservesOriginalAndIgnoreIsNeverOverwritten`; full focused race Vault27.052s.
- [x] `transient_fts_failure_recovers_both_new_and_changed_bodies` — source line 173; `engine_fts_test.go::TestSourceTransientFTSProbeFailureRemainsRetryableAndRepairsBothBodies`; full focused race Vault27.052s.
- [ ] `unsupported_fts_does_not_force_reparsing_unchanged_notes` — source line 221; Go mapping pending.
- [x] `cross_workspace_registration_serializes_check_and_insert` — source line 234; `store_test.go::TestSourceGlobalRegistrationIsSerializedAcrossWorkspaces`; full focused race Vault27.052s.
- [x] `legacy_duplicate_roots_share_compare_and_set_lock` — source line 269; `durability_test.go::TestSourceLegacyDuplicateRootsShareCASGate`; full focused race Vault27.052s.

## src/parse.rs (21)

- [x] `frontmatter_splits_and_parses` — source line 615; `parse_test.go::TestSourceFrontmatter`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `frontmatter_tags_and_aliases_dedupe_in_order` — source line 632; `parse_test.go::TestSourceFrontmatter`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `frontmatter_multiline_scalar_and_block_tags` — source line 639; `parse_test.go::TestSourceFrontmatter`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `broken_yaml_is_fail_soft` — source line 647; `parse_test.go::TestSourceFrontmatter`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `no_frontmatter` — source line 654; `parse_test.go::TestSourceFrontmatter`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `wikilink_forms` — source line 662; `parse_test.go::TestSourceWikilinkForms`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `markdown_links_local_and_external` — source line 674; `parse_test.go::TestSourceMarkdownLinks`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `code_is_excluded` — source line 687; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `comments_are_excluded` — source line 695; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `tags_inline_nested_and_not_headings` — source line 702; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `headings_collected` — source line 710; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `rewrite_preserves_everything_else` — source line 722; `parse_test.go::TestSourceRewriteBytePreservation`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `rewrite_keeps_titles_angle_brackets_and_long_fences` — source line 745; `parse_test.go::TestSourceRewriteBytePreservation`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `extractor_matches_rewriter_code_rules` — source line 776; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `rewrite_noop_is_bytes_identical` — source line 785; `parse_test.go::TestSourceRewriteBytePreservation`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `rewrite_keeps_the_frontmatter_fences_verbatim` — source line 798; `parse_test.go::TestSourceRewriteBytePreservation`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `unicode_safe` — source line 805; `parse_test.go::TestSourceCodeCommentsTagsAndHeadings`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `derive_title_frontmatter_wins` — source line 812; `parse_test.go::TestSourceDerivedTitle`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `derive_title_h1_fallback_for_reserved_index` — source line 818; `parse_test.go::TestSourceDerivedTitle`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `derive_title_parent_dir_for_reserved_without_h1` — source line 832; `parse_test.go::TestSourceDerivedTitle`; focused race passed1.855s; YAML oracle20cases passed.
- [x] `derive_title_stem_last_resort` — source line 846; `parse_test.go::TestSourceDerivedTitle`; focused race passed1.855s; YAML oracle20cases passed.

## src/performance_tests.rs (42)

- [ ] `backlink_context_reads_are_bounded_to_the_requested_window` — source line 19; Go mapping pending.
- [ ] `warm_status_and_scoped_reads_do_not_recount_notes_and_links` — source line 53; Go mapping pending.
- [x] `case_only_rename_preserves_distinct_destination_or_renames_one_entry` — source line 74; `rename_test.go::TestSourceCaseOnlyRenamePrunesOldSpellingAndRefusesDistinctHardlink (actual Darwin realpath/hardlink fixture)`; full focused race Vault27.052s.
- [ ] `warm_save_does_not_scan_unrelated_files` — source line 103; Go mapping pending.
- [ ] `warm_directory_reads_do_not_reload_all_rows` — source line 173; Go mapping pending.
- [ ] `oversized_note_is_metadata_only` — source line 188; Go mapping pending.
- [ ] `unchanged_scan_keeps_indexes_and_generation` — source line 211; Go mapping pending.
- [ ] `scan_many_added_targets_reconciles_links_once` — source line 226; Go mapping pending.
- [x] `cold_hydration_serializes_save` — source line 266; `publication_test.go::TestSourceColdHydrationSerializesRealSave`; full focused race Vault27.052s.
- [x] `scan_cannot_overwrite_newer_api_delta` — source line 297; `publication_test.go::TestSourcePausedScanCannotOverwriteAPIDeltaAndPendingKickIsDrained`; full focused race Vault27.052s.
- [x] `incomplete_walk_preserves_indexed_notes` — source line 322; `publication_test.go::TestSourceIncompleteAndReappearedWalkPreserveIndexedRows`; full focused race Vault27.052s.
- [x] `reappeared_removal_candidate_is_retained` — source line 334; `publication_test.go::TestSourceIncompleteAndReappearedWalkPreserveIndexedRows`; full focused race Vault27.052s.
- [x] `scan_folder_rename_fences_descendants` — source line 355; `publication_test.go::TestSourceFolderRenameFencesDescendantsAndUnregisterRetiresPausedScan`; full focused race Vault27.052s.
- [ ] `index_delta_rolls_back_derived_rows_and_keeps_source` — source line 395; Go mapping pending.
- [x] `size_limited_note_shrinking_restores_content_index` — source line 424; `durability_test.go::TestSourceOversizedShrinkAndLegacyMetadataRepair`; full focused race Vault27.052s.
- [x] `warm_directories_scale_to_twenty_thousand_indexed_files` — source line 453; `scale_test.go::TestSourceTwentyThousandIndexedNotesKeepWarmDirectoryReadsLocal`; full focused race Vault27.052s.
- [ ] `unregister_releases_cached_indexes` — source line 498; Go mapping pending.
- [ ] `failed_structural_scan_retries_link_reconciliation` — source line 510; Go mapping pending.
- [ ] `removal_failure_keeps_derived_note_atomic` — source line 534; Go mapping pending.
- [x] `unregister_retires_a_paused_scan` — source line 553; `publication_test.go::TestSourceFolderRenameFencesDescendantsAndUnregisterRetiresPausedScan`; full focused race Vault27.052s.
- [ ] `external_content_only_change_avoids_global_pass_and_delta_keeps_scan_clock` — source line 576; Go mapping pending.
- [x] `basename_candidate_changes_reconcile_existing_incoming_links` — source line 599; `publication_test.go::TestSourceBasenameCandidateChangesReconcileExistingIncoming`; full focused race Vault27.052s.
- [x] `legacy_oversized_rows_reindex_without_signature_change` — source line 632; `durability_test.go::TestSourceOversizedShrinkAndLegacyMetadataRepair`; full focused race Vault27.052s.
- [ ] `artifact_index_failure_marks_cache_for_repair` — source line 656; Go mapping pending.
- [x] `canceled_after_sql_commit_never_leaves_a_fresh_stale_cache` — source line 687; `publication_test.go::TestSourceCanceledCommittedPublicationsInvalidateEveryCache`; full focused race Vault27.052s.
- [x] `canceled_scan_file_and_removal_publications_invalidate_the_cache` — source line 728; `publication_test.go::TestSourceCanceledCommittedPublicationsInvalidateEveryCache`; full focused race Vault27.052s.
- [x] `held_file_stat_timestamp_matches_standard_metadata_precision` — source line 772; `files_unix_test.go::TestSourceHeldFileTimestampRetainsNanosAndSaturatesEachOperation`; full focused race Vault27.052s.
- [ ] `backlink_context_is_cached_per_source_hash` — source line 794; Go mapping pending.
- [ ] `quiet_rescan_writes_no_scan_state` — source line 814; Go mapping pending.
- [x] `revision_listing_reads_only_the_path_index` — source line 843; `recovery_scale_test.go::TestSourceFiveThousandRevisionListingUsesOnlyPathIndex (debug250ms budget only; optimized50ms unmeasured)`; full focused race Vault27.052s.
- [ ] `revision_listing_at_50k_revisions_reads_only_the_path_index` — source line 851; Go mapping pending.
- [x] `body_only_save_keeps_graph_generation_and_cached_graph` — source line 950; `graph_test.go::TestSourceAPIBodyOnlySaveKeepsGraphAndLinkChangeRebuilds`; full focused race Vault27.052s.
- [ ] `local_graph_bfs_uses_indexed_neighbourhood` — source line 983; Go mapping pending.
- [ ] `search_filters_apply_before_the_limit_without_full_reads` — source line 1037; Go mapping pending.
- [x] `rename_survives_a_failed_link_rewrite` — source line 1095; `rename_test.go::TestSourceRenameFailureReportsSourceAndStillPublishesMove`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `rename_finishes_after_its_request_is_dropped` — source line 1118; `rename_test.go::TestSourceRenameContinuesAfterCallerCancellationAndEngineJoins`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [ ] `autosaves_coalesce_into_one_deduped_revision` — source line 1163; Go mapping pending.
- [ ] `legacy_revision_layout_still_restores` — source line 1234; Go mapping pending.
- [ ] `status_polls_reuse_counts_and_skip_walks_when_watched` — source line 1263; Go mapping pending.
- [ ] `scale_1k_notes_hot_reads_within_budget` — source line 1411; Go mapping pending.
- [ ] `scale_10k_notes_hot_reads_within_budget` — source line 1417; Go mapping pending.
- [ ] `new_note_reconciles_only_candidate_links` — source line 1425; Go mapping pending.

## src/prepare.rs (2)

- [x] `exact_threshold_hash_and_metadata_policy` — source line 225; `prepare_test.go::TestSourcePreparationThresholdHashesFullBytesAndDoesNotTruncateSource`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `preparation_admission_bounds_waiting_work_and_cancellation` — source line 244; `prepare_test.go::TestSourcePreparationBoundedAdmissionAndCancellation`; scoped race verified (latest OKF1.884s; prior full9.988s).

## src/recovery.rs (4)

- [x] `a_deleted_recovery_dir_gets_its_gitignore_back` — source line 922; `recovery_test.go::TestSourceRevisionPrepareCommitCoalesceAndHardLinkedBefore`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `probe_reports_only_recovery_dirs_git_tracks` — source line 947; `tracked_test.go::TestSourceTrackedRecoveryUsesActualPrivateGitIndex`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `covered_paths_and_folder_descendants_are_skipped` — source line 998; `recovery_test.go::TestSourceLegacyTrashCoverageChecksWholePathComponents`; full focused race Vault27.052s.
- [ ] `large_trash_dedup_is_linear` — source line 1024; Go mapping pending.

## src/resolve.rs (7)

- [x] `absolute_form` — source line 173; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `relative_form` — source line 181; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `root_relative_wikilink_without_ext` — source line 197; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `unique_basename_case_insensitive` — source line 205; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `ambiguous_basename_unresolved` — source line 217; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `dotted_note_names_resolve` — source line 222; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.
- [x] `attachment_with_extension` — source line 243; `resolve_test.go::TestSourceResolution`; focused race passed1.855s.

## src/scan.rs (4)

- [x] `walk_skips_hidden_trash_and_lists_notes_vs_files` — source line 231; `scan_test.go::TestSourceWalkHiddenAttachmentsAndSymlinks`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `walk_skips_symlinks` — source line 254; `scan_test.go::TestSourceWalkHiddenAttachmentsAndSymlinks`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `exact_regular_file_matches_bytes_not_case_or_symlinks` — source line 271; `scan_test.go::TestSourceExactFileAndDiff`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `diff_detects_add_change_remove` — source line 287; `scan_test.go::TestSourceExactFileAndDiff`; scoped race verified (latest OKF1.884s; prior full9.988s).

## src/store.rs (3)

- [x] `batched_file_upserts_and_removals` — source line 1489; `store_notes_test.go::TestSourceFileBatchOnlyTouchesListedVaultAndOddPaths`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `replace_and_remove_go_through_the_rowid_map` — source line 1560; `store_fts_test.go::TestSourceDirectFTSReplaceRemoveAndIndexedPlan`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `legacy_index_gets_its_map_built_and_deduplicated` — source line 1596; `store_fts_test.go::TestSourceFTSRowidMapReplacesWithoutDuplicatesAndRepairsLegacy`; scoped race verified (latest OKF1.884s; prior full9.988s).

## src/watch.rs (5)

- [ ] `watcher_started_for_an_unregistered_vault_is_dropped` — source line 333; Go mapping pending.
- [x] `empty_directory_events_are_detected_and_publish_generation` — source line 353; `watch_test.go::TestSourceWatchDirectoryAndFileSignatureChecks`; watcher focused race3.160s and full12.253s. Native stream gate remains separate.
- [x] `continuous_events_do_not_starve_index_refresh` — source line 378; `watch_test.go::TestSourceWatchContinuousEventsPublishBeforeQuietAndJoin`; watcher focused race3.160s and full12.253s. Native stream gate remains separate.
- [x] `overflow_published_after_queue_drain_still_wakes_consumer` — source line 417; `watch_test.go::TestSourceWatchIndexablePathsAndLateOverflowWake`; watcher focused race3.160s and full12.253s. Native stream gate remains separate.
- [x] `hidden_and_outside_paths_are_not_indexable` — source line 438; `watch_test.go::TestSourceWatchIndexablePathsAndLateOverflowWake`; watcher focused race3.160s and full12.253s. Native stream gate remains separate.

## tests/engine.rs (32)

- [ ] `scan_indexes_notes_links_tags` — source line 67; Go mapping pending.
- [ ] `wikilink_basename_resolution` — source line 109; Go mapping pending.
- [ ] `dir_listing_and_switcher_and_search` — source line 123; Go mapping pending.
- [ ] `write_read_conflict_delete_roundtrip` — source line 191; Go mapping pending.
- [ ] `write_text_file_is_guarded_versioned_and_scanned` — source line 235; Go mapping pending.
- [ ] `concurrent_text_file_writes_with_one_hash_yield_exactly_one_conflict` — source line 329; Go mapping pending.
- [ ] `create_only_text_write_does_not_replace_an_unreadable_existing_file` — source line 363; Go mapping pending.
- [ ] `parent_swap_after_validation_cannot_redirect_text_write_outside_vault` — source line 387; Go mapping pending.
- [ ] `rename_rewrites_links_on_disk` — source line 448; Go mapping pending.
- [ ] `folder_rename_updates_absolute_and_relative_links` — source line 476; Go mapping pending.
- [ ] `path_traversal_rejected` — source line 500; Go mapping pending.
- [ ] `vaults_are_global_across_workspaces` — source line 522; Go mapping pending.
- [ ] `graph_full_local_and_flags` — source line 532; Go mapping pending.
- [ ] `graph_attributes_survive_pruning_and_fold_type_case` — source line 649; Go mapping pending.
- [x] `okf_validation_and_indexes` — source line 752; `okf_test.go::TestSourceOKFValidationOptionalMetadataAndGeneratedIndexes`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [ ] `external_edit_is_picked_up_by_rescan` — source line 808; Go mapping pending.
- [ ] `regression_note_read_returns_hash_and_metadata_for_the_bytes_served` — source line 835; Go mapping pending.
- [ ] `regression_concurrent_markdown_compare_and_set_accepts_one_writer` — source line 851; Go mapping pending.
- [ ] `regression_trash_never_replaces_a_previous_deleted_version` — source line 885; Go mapping pending.
- [ ] `trash_restore_preserves_paths_and_refuses_to_overwrite` — source line 911; Go mapping pending.
- [ ] `revision_history_records_before_after_and_restores_with_conflict_guard` — source line 944; Go mapping pending.
- [ ] `content_generation_changes_for_edits_but_not_unchanged_scans` — source line 980; Go mapping pending.
- [ ] `recovery_records_survive_engine_restart_and_guard_hidden_symlinks` — source line 996; Go mapping pending.
- [x] `okf_v02_metadata_is_optional_and_generated_at_replaces_timestamp` — source line 1027; `okf_test.go::TestSourceOKFValidationOptionalMetadataAndGeneratedIndexes`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [x] `okf_index_generation_preserves_declared_version` — source line 1050; `okf_test.go::TestSourceOKFValidationOptionalMetadataAndGeneratedIndexes`; scoped race verified (latest OKF1.884s; prior full9.988s).
- [ ] `regression_symlinked_note_does_not_wedge_scans_or_pruning` — source line 1073; Go mapping pending.
- [ ] `regression_asset_symlink_cannot_escape_the_vault` — source line 1101; Go mapping pending.
- [ ] `regression_rename_rewrite_never_retargets_links` — source line 1126; Go mapping pending.
- [x] `regression_case_only_rename_prunes_old_row` — source line 1175; `rename_test.go::TestSourceCaseOnlyRenamePrunesOldSpellingAndRefusesDistinctHardlink (actual Darwin case fixture)`; full focused race Vault27.052s.
- [ ] `history_and_trash_directories_are_gitignored` — source line 1208; Go mapping pending.
- [ ] `vault_above_a_protected_dir_neither_indexes_nor_moves_it` — source line 1245; Go mapping pending.
- [ ] `firmlink_spelled_roots_are_refused_for_non_root` — source line 1302; Go mapping pending.

## tests/http.rs (6)

- [x] `text_file_route_accepts_decoded_content_through_four_mib_and_rejects_next_byte` — source line 101; `http_test.go::TestSourceHTTPTextDecodedFourMiBLimitIncludesWorstCaseEscaping`; full focused race Vault27.052s.
- [x] `text_file_route_requires_editor_role` — source line 162; `http_test.go::TestSourceHTTPRealRoleGatesReadPOSTsAndRecoveryRoundtrip`; full focused race Vault27.052s.
- [x] `recovery_routes_require_editor_for_restore_and_allow_viewer_reads` — source line 171; `http_test.go::TestSourceHTTPRealRoleGatesReadPOSTsAndRecoveryRoundtrip + TestSourceHTTPRevisionDetailRestoreAndAssetWire`; full focused race Vault27.052s.
- [x] `note_wire_metadata_reports_index_limit_without_truncating_source` — source line 210; `http_test.go::TestSourceHTTPSizeLimitedNoteKeepsFullSourceBytes`; full focused race Vault27.052s.
- [ ] `non_root_register_refuses_root_home_data_dir_and_their_ancestors` — source line 273; Go mapping pending.
- [ ] `asset_route_refuses_key_like_files` — source line 337; Go mapping pending.

## Remaining scale and platform boundaries

`scale_extended_test.go` stages source10k hot-path and50k revision-index assertions behind `vault_scale`; these have not run. The normal1k-file/20k-metadata/5k-history gates ran with race and their measurements are recorded in `PARITY.md`; optimized-release50ms history budget remains unmeasured. Native watcher delivery and Darwin realpath/case-only/hardlink gates were separately executed by the coordinator on private fixtures, not inferred from the ordinary test suite. Linux invalid-UTF8 fixture execution and Linux native watcher remain pending. Source rename final-symlink read/replacement and write protected-guard asymmetry are explicit source quirks with private regression coverage, not broad confinement guarantees.
