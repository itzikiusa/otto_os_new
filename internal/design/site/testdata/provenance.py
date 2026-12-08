#!/usr/bin/env python3
"""Case-level source provenance; does not certify assertion-expression parity."""
import hashlib,json,re
from pathlib import Path
ROOT=Path(__file__).resolve().parents[4]
SRC=Path('/Users/otto-dev/claude_ade')
PIN='1f2ef5417569cd885d4768c34f10deca770c4b6d'
M={
 'site/schema.rs':{
 'catalog_names_are_unique_and_media_slots_use_known_blocks':'schema_test.go:TestSourceCatalogAndMediaSlots',
 'parse_is_lenient_on_missing_fields_and_collects_rendered_refs':'schema_test.go:TestSourceSiteParseDefaultsAndRenderedRefs',
 'typed_round_trip_omits_absent_provenance_and_stays_valid':'schema_test.go:TestSourceTypedRoundTripOmitsAbsentProvenance'},
 'site/theme.rs':{
 'a_v1_kit_becomes_brand_vars_and_bound_slots':'theme_test.go:TestSourceV1KitBecomesBrandVarsAndBoundSlots',
 'no_kit_means_defaults_and_legacy_kits_still_read':'theme_test.go:TestSourceDefaultAndLegacyThemes',
 'backgrounds_resolve_to_vars_with_a_tone':'theme_test.go:TestSourceBackgroundVariablesAndTone',
 'colour_math_and_sanitizing':'theme_test.go:TestSourceColourMathAndSanitizing'},
 'site/render.rs':{
 'every_block_renders_a_scoped_section_without_scripts':'render_test.go:TestSourceEveryBlockRendersScopedSectionWithoutScripts',
 'copy_is_escaped_and_links_are_sanitized':'render_test.go:TestSourceCopyEscapedAndLinksSanitized',
 'sections_carry_tone_spacing_motion_and_breakpoint_classes':'render_test.go:TestSourceSectionToneSpacingMotionAndBreakpoints',
 'embeds_render_the_poster_or_a_stand_in':'render_test.go:TestSourceEmbedsRenderPosterOrStandIn',
 'documents_have_a_title_lang_and_the_stylesheet':'render_test.go:TestSourceDocumentsTitleLangStylesheet'},
 'site/export.rs':{
 'the_static_site_has_pages_one_stylesheet_with_tokens_assets_and_the_manifest':'export_test.go:TestSourceStaticSitePagesStylesheetAssetsManifest',
 'previews_inline_the_css_and_keep_links_inside_the_route':'export_test.go:TestSourcePreviewInlineCSSAndRouteLinks',
 'archive_rejects_legacy_collisions_and_counts_zip_overhead':'export_test.go:TestSourceArchiveCollisionAndOverheadBudget'},
 'site/zip.rs':{
 'crc32_matches_the_standard_check_value':'export_test.go:TestSourceZIPCRCAndByteRoundTrip',
 'a_written_archive_reads_back_byte_for_byte':'export_test.go:TestSourceZIPCRCAndByteRoundTrip',
 'dos_timestamps_pack_fields':'export_test.go:TestSourceZIPCRCAndByteRoundTrip'},
 'site/http.rs':{
 'invalid_site_documents_are_refused_on_save':'http_test.go:TestSourceInvalidSiteSaveIsRefusedByActualSharedService',
 'zip_export_ships_pages_one_stylesheet_with_tokens_and_records_a_pinned_publish':'http_test.go:TestSourceZIPExportActualServiceRecordsPinnedPublish',
 'local_publish_and_preview_render_pages_inside_the_route':'http_test.go:TestSourceLocalPublishPreviewAndPolicy',
 'images_are_sniffed_and_query_values_sanitized':'http_test.go:TestSourceAssetSniffQueryAndBudgetBeforeRead',
 'published_poster_survives_thumbnail_replacement':'http_test.go:TestSourcePublishedPosterSurvivesThumbnailReplacement',
 'export_budget_rejects_next_asset_before_read':'http_test.go:TestSourceAssetSniffQueryAndBudgetBeforeRead',
 'asset_reader_enforces_aggregate_budget_before_loading_next_blob':'http_test.go:TestSourceAssetSniffQueryAndBudgetBeforeRead'},
 'brand/doc.rs':{
 'model_normalizes_and_flattens':'model_test.go:TestSourceModelNormalizesAndFlattens',
 'model_skips_what_does_not_validate':'model_test.go:TestSourceModelSkipsWhatDoesNotValidate',
 'css_names_are_kebab_and_type_styles_expand':'model_test.go:TestSourceCSSVariablesExpandTypeStylesAndHelpers',
 'helpers':['model_test.go:TestSourceReusedBrandURIAndColorHelpers','model_test.go:TestSourceCSSNamesAndFontRoles','model_test.go:TestSourceCSSVariablesExpandTypeStylesAndHelpers']}}
def sha(b):return hashlib.sha256(b).hexdigest()
def testref(base,ref):
 file,name=ref.split(':');path=ROOT/'internal/design'/base/file;s=path.read_text();m=re.search(r'^func '+name+r'\(',s,re.M)
 if not m:raise ValueError((path,name))
 end=re.search(r'^func ',s[m.end():],re.M);endat=m.end()+end.start() if end else len(s)
 return {'path':str(path.relative_to(ROOT)),'function':name,'line':s[:m.start()].count('\n')+1,'body_sha256':sha(s[m.start():endat].encode())}
for base in ['site','brand']:
 cases=[];sources={}
 for rel,links in M.items():
  if not rel.startswith(base+'/'):continue
  path=SRC/'crates/otto-design/src'/rel;s=path.read_text();sources[str(path.relative_to(SRC))]=sha(path.read_bytes())
  for name,refs in links.items():
   m=re.search(r'^    (?:async )?fn '+name+r'\(',s,re.M)
   if not m:raise ValueError((path,name))
   nexttest=re.search(r'^    #\[(?:tokio::)?test\]',s[m.end():],re.M);end=m.end()+nexttest.start() if nexttest else s.rfind('\n}')
   body=s[m.start():end]
   cases.append({'source':str(path.relative_to(SRC)),'function':name,'start_line':s[:m.start()].count('\n')+1,'end_line':s[:end].count('\n')+1,'body_sha256':sha(body.encode()),'assert_macro_sites':len(re.findall(r'\bassert(?:_eq|_ne)?!\s*\(',body)),'go':[testref(base,r) for r in ([refs] if isinstance(refs,str) else refs)]})
 prod={str(p.relative_to(ROOT)):sha(p.read_bytes()) for p in sorted((ROOT/'internal/design'/base).glob('*.go'))}
 out={'source_pin':PIN,'scope':'Authored case-level links, not an independent expression-by-expression assertion certification. Validators/extraction remain existing designhall provenance. Static rendering is not a full Rust/Go markup differential oracle.','source_cases':len(cases),'source_assert_macro_sites':sum(c['assert_macro_sites'] for c in cases),'source_hashes':sources,'go_hashes':prod,'cases':cases}
 dest=ROOT/'internal/design'/base/'testdata/source.json';dest.write_text(json.dumps(out,indent=2)+'\n');print(base,out['source_cases'],out['source_assert_macro_sites'])
