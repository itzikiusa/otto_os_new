"""Refresh bounded content-phase provenance; read source only, write this package.

Case links are intentionally not represented as independently certified
assertion-to-assertion mappings. Each original macro remains visible for review.
"""
from pathlib import Path
import hashlib,json,re
ROOT=Path(__file__).resolve().parents[3]
SRC=Path('/Users/otto-dev/claude_ade')
PKG=ROOT/'internal/designhall'
def sha(s):return hashlib.sha256(s.encode()).hexdigest()
bindings={
'uri.rs':[
('parses_every_selector_and_node','uri_test.go',['TestURIParsesEverySelectorAndNode']),
('rejects_malformed_references','uri_test.go',['TestURIRejectsMalformedReferences']),
('scan_finds_references_in_free_text','uri_test.go',['TestURIScanFindsReferencesInFreeText']),
('scan_is_safe_on_multibyte_text_and_bounded','uri_test.go',['TestURIScanMultibyteAndBounded'])],
'format.rs':[
('every_format_is_unique_and_homed_in_a_real_studio','format_test.go',['TestFormatEveryFormatUniqueAndHomed']),
('validate_checks_shape_per_encoding','format_test.go',['TestFormatValidateChecksShape']),
('default_content_is_valid_for_every_non_binary_format','format_test.go',['TestFormatDefaultsValidate']),
('event_content_skips_binaries_and_oversized_payloads','format_test.go',['TestFormatEventContentBound'])],
'extract.rs':[
('html_src_embeds_href_references_and_text_is_visible_only','extract_test.go',['TestExtractHTMLVisibleTextAndAttributeRelations']),
('mermaid_click_lines_describe_with_their_node','extract_test.go',['TestExtractDiagramSourceNodes']),
('scene3d_gltf_embeds_legacy_attachment_and_indexes_names','extract_test.go',['TestExtractSceneLegacyAndSearchNames']),
('scene3d_v2_links_models_and_brand_and_indexes_tokens_and_views','extract_test.go',['TestExtractSceneV2ModelsBrandTokensAndViews']),
('site_blocks_use_key_based_rels_and_report_malformed','extract_test.go',['TestExtractSiteKeysAndMalformedRefs']),
('otto_canvas_indexes_its_inner_source','extract_test.go',['TestExtractCanvasInnerSource']),
('binaries_and_garbage_never_panic','extract_test.go',['TestExtractBinariesAndGarbage']),
('node_ids_cover_json_and_html','extract_test.go',['TestExtractNodeIDsJSONAndHTML'])],
'brand/doc.rs':[
('a_full_kit_and_the_default_doc_validate','format_test.go',['TestBrandFullOriginalAcmeDocument','TestBrandValidatorOptionalAndDefault']),
('bad_tokens_are_reported_by_path','format_test.go',['TestBrandBadTokensReportedByPath']),
('too_many_tokens_are_refused','format_test.go',['TestBrandTooManyTokens'])],
'brand/extract.rs':[
('logos_embed_and_text_has_tokens_and_voice','extract_test.go',['TestExtractBrandLogosTokensAndVoice']),
('malformed_and_non_json_are_reported_not_fatal','extract_test.go',['TestExtractBrandMalformedAndNonJSON'])],
'site/validate.rs':[
('the_stored_default_and_a_real_page_are_valid','site_validate_test.go',['TestSiteStoredDefaultAndRealPageValid']),
('loose_documents_other_tools_write_still_save','site_validate_test.go',['TestSiteLooseDocumentsStillSave']),
('structure_ids_blocks_and_enums_are_checked','site_validate_test.go',['TestSiteStructureIDsBlocksEnums']),
('unsafe_urls_are_refused_with_their_path','site_validate_test.go',['TestSiteUnsafeURLsRefusedWithPath']),
('scheme_and_data_image_helpers','site_validate_test.go',['TestSiteSchemeAndDataImageHelpers']),
('rejects_colliding_page_routes_and_output_names','site_validate_test.go',['TestSiteRejectsCollidingPageRoutes'])],
'site/extract.rs':[
('embeds_brand_images_and_provenance_are_linked_to_their_section','extract_test.go',['TestExtractSiteOriginalEmbedBrandImagesProvenanceAndCopy']),
('malformed_references_are_reported_and_garbage_never_panics','extract_test.go',['TestExtractSiteOriginalMalformedAndLegacy'])],
'diff.rs':[
('json_diff_matches_objects_by_id_and_is_bounded','diff_test.go',['TestDiffJSONMatchesObjectsByIDAndBounded']),
('text_and_binary_summaries_carry_no_content','diff_test.go',['TestDiffTextAndBinaryCarryNoContent'])],
'service.rs':[
('opposing_explicit_links_cannot_both_pass_cycle_validation','service_edges_test.go',['TestServiceOpposingExplicitLinksCannotBothPassCycleValidation']),
('extracted_and_explicit_links_share_cycle_validation_ownership','service_edges_test.go',['TestServiceOpposingExtractedAndExplicitLinksShareGraphOwnership']),
('pure_helpers_bound_and_clean_inputs','diff_test.go',['TestServicePureHelpersBoundAndClean','TestServiceDecodeContentSourceSTANDARDAndPrecedence']),
('aliased_service_instances_serialize_commit_publication','service_test.go',['TestServiceAliasesSerializeFullPublication']),
('stale_artifact_snapshot_cannot_deduplicate_over_a_new_head','service_test.go',['TestServiceStaleSnapshotCannotDeduplicateNewHead']),
('create_save_dedup_conflict_and_working_copy','service_test.go',['TestServiceCreateSaveDedupConflictAndWorkingCopy']),
('links_extract_on_save_report_broken_and_reject_cycles','service_test.go',['TestServiceLinksBrokenCyclesAndExplicitGate']),
('thumbnail_waits_for_metadata_publication_through_alias_root','service_metadata_test.go',['TestServiceThumbnailWaitsForAliasedMetadataPublication']),
('thumbnail_stale_snapshot_does_not_skip_requested_restore_or_gc','service_metadata_test.go',['TestServiceThumbnailStaleSnapshotRestoresAndGCs']),
('aliased_metadata_patches_preserve_independent_acknowledged_edits','service_metadata_test.go',['TestServiceAliasedMetadataPatchesPreserveAcknowledgedEdits']),
('metadata_and_approval_share_canonical_publication_boundary','service_metadata_test.go',['TestServiceMetadataAndApprovalShareCanonicalPublicationBoundary']),
('approve_notifies_follow_approved_consumers_and_signals_flow','service_metadata_test.go',['TestServiceApproveNotifiesAndSignalsFlow']),
('big_saves_index_and_meta_updates_reuse_the_indexed_body','service_search_test.go',['TestServiceBigSaveMetadataReusesIndexedBodyAfterBlobStoreRemoval']),
('hard_delete_gcs_its_blobs_but_keeps_shared_ones','service_metadata_test.go',['TestServiceHardDeleteGCsPrivateBytesKeepsSharedAndSweepsOrphan']),
('update_meta_thumbnail_replacement_gcs_the_old_blob','service_metadata_test.go',['TestServiceUpdateMetaThumbnailReplacementGCsOldBlob'])]}
bindings['retention.rs']=[
('squashes_autosaves_per_window_and_keeps_everything_else','retention_test.go',['TestRetentionSquashesWindowsKeepsOtherKinds']),
('scheduler_config_follows_the_toggle_unless_env_forces_it','retention_test.go',['TestRetentionConfigToggleAndEnv']),
('due_runs_at_most_once_a_day_and_never_when_off','retention_test.go',['TestRetentionDueAtMostDailyAndNeverOff']),
('protected_and_head_are_never_candidates','retention_test.go',['TestRetentionProtectedHeadAndUnorderedSequence'])]
bindings['service.rs'] += [
('fork_story_link_search_and_opt_in_prune','retention_test.go',['TestServiceForkStorySearchAndOptInPrune']),
('scheduled_prune_skips_recent_history_and_gcs_old_autosaves','retention_test.go',['TestServiceScheduledPreviewManualPassAndStorage'])]
bindings['format/scene3d.rs']=[
('validates_the_spec_example_and_the_empty_scene','scene3d_test.go',['TestScene3DValidatesSpecAndEmpty']),
('rejects_unknown_types_bad_numbers_and_unsafe_ids','scene3d_test.go',['TestScene3DRejectsUnknownTypesBadNumbersUnsafeIDs']),
('rejects_oversized_documents','scene3d_test.go',['TestScene3DRejectsOversizedDocuments']),
('v2_documents_validate_and_v1_stays_readable','scene3d_test.go',['TestScene3DV2AndV1Compatibility']),
('v2_rejects_bad_tokens_uris_states_and_ranges','scene3d_test.go',['TestScene3DV2RejectsBadTokensURIsStatesRanges'])]
bindings['@server/design_hall.rs']=[('scene3d_content_is_schema_validated','scene3d_test.go',['TestScene3DHostValidatorAndValueBeforeTypedSemantics'])]

def source_assertions(body,offset):
 out=[]
 for m in re.finditer(r'\bassert(?:_eq|_ne)?!\(',body):
  i=m.end();depth=1
  while i<len(body) and depth:
   c=body[i]
   # Rust byte/raw-string content cannot affect delimiter ownership.
   raw=re.match(r'(?:b)?r(#+)?"',body[i:])
   if raw:
    terminal='"'+(raw.group(1) or '');end=body.find(terminal,i+raw.end());i=len(body) if end<0 else end+len(terminal);continue
   if c=='"':
    i+=1
    while i<len(body):
     if body[i]=='\\':i+=2
     elif body[i]=='"':i+=1;break
     else:i+=1
    continue
   if body.startswith('//',i):
    end=body.find('\n',i);i=len(body) if end<0 else end+1;continue
   if c=='(':depth+=1
   elif c==')':depth-=1
   i+=1
  expression=body[m.start():i]
  out.append({'source_line':offset+body[:m.start()].count('\n'),'expression':expression,'sha256':sha(expression),'status':'inventory_retained_case_linked_pending_independent_expression_review'})
 return out
cases=[];files=set()
for relative,items in bindings.items():
 path=(SRC/'crates/otto-server/src'/relative.removeprefix('@server/')) if relative.startswith('@server/') else SRC/'crates/otto-design/src'/relative;text=path.read_text();files.add(path)
 for name,gofile,tests in items:
  m=re.search(r'(?m)^    (?:async )?fn '+re.escape(name)+r'\(',text);assert m,name
  end=re.search(r'(?m)^    }(?:\n|$)',text[m.end():]);assert end,name
  finish=m.end()+end.end();body=text[m.start():finish];line=text[:m.start()].count('\n')+1
  targets=[]
  go=PKG/gofile;gt=go.read_text()
  for test in tests:
   gm=re.search(r'(?m)^func '+re.escape(test)+r'\(',gt);assert gm,test
   nxt=re.search(r'(?m)^func ',gt[gm.end():]);ge=len(gt) if nxt is None else gm.end()+nxt.start();gb=gt[gm.start():ge]
   targets.append({'file':str(go.relative_to(ROOT)),'test':test,'line':gt[:gm.start()].count('\n')+1,'body_sha256':sha(gb)})
  cases.append({'source_file':str(path.relative_to(SRC)),'source_test':name,'source_start':line,'source_end':line+body.count('\n')-1,'source_body_sha256':sha(body),'source_assertions':source_assertions(body,line),'go_case_links':targets,'status':'author_case_linked_private_race_observed_not_independent_expression_certification'})
all_files=sorted((p for p in PKG.glob('*.go')),key=str)
proof={'source_pin':'1f2ef5417569cd885d4768c34f10deca770c4b6d','scope':'Content read/create/save, metadata/approval/thumbnail/delete/signals, explicit retention/planner/storage and full Scene3D validation; no HTTP/daemon/scheduler/import activation','source_files':[{'file':str(p.relative_to(SRC)),'sha256':sha(p.read_text())} for p in sorted(files)],'go_files':[{'file':str(p.relative_to(ROOT)),'sha256':sha(p.read_text())} for p in all_files],'source_case_count':len(cases),'source_direct_assertion_inventory_sites':sum(len(c['source_assertions']) for c in cases),'count_caveat':'Macro sites inside loops/branches are not runtime counts. Case links are author provenance, not independent expression-by-expression certification. Unbound family cases and extra private controls are not counted here.','source_cases':cases}
(PKG/'testdata/content-source.json').write_text(json.dumps(proof,indent=2,ensure_ascii=False)+'\n')
print('case links',proof['source_case_count'],'source macro inventory sites',proof['source_direct_assertion_inventory_sites'])
