"""Author case links and verbatim source assertion inventory, not certification."""
from pathlib import Path
import hashlib,json,re,runpy
ROOT=Path(__file__).resolve().parents[3]
PKG=ROOT/'internal/designhallhttp'
SRC=Path('/Users/otto-dev/claude_ade')
helpers=runpy.run_path(str(ROOT/'internal/designhall/testdata/content_provenance.py'))
sha=helpers['sha']; assertions=helpers['source_assertions']
bindings=[
('project_artifact_content_version_roundtrip','source_fts_test.go',['TestProjectArtifactContentVersionRoundtrip']),
('workspace_rbac_links_and_signals','edges_test.go',['TestSourceWorkspaceRBACLinksAndSignals']),
('restored_reference_added_and_forked_signals_need_their_key','edges_test.go',['TestSourceSignalsRequireTheirPayloadKeys']),
('artifact_list_pages_by_cursor_and_carries_story_ids','routes_test.go',['TestSourceArtifactCursorPagesAndStoryProjection']),
('bulk_links_read_many_artifacts_in_one_call','edges_test.go',['TestSourceBulkLinksSkipInvisibleAndMissing']),
('rendered_thumbnails_are_sniffed_capped_and_never_bump_updated_at','edges_test.go',['TestSourceRenderedThumbnailsAndSHAKeyedCacheGC']),
('conditional_gets_answer_304_and_versions_are_immutable','edges_test.go',['TestSourceConditionalContentAndRestore']),
('restore_recommits_an_old_version_server_side','edges_test.go',['TestSourceConditionalContentAndRestore']),
('sha_keyed_thumbnails_cache_forever_and_replaced_ones_are_gcd','edges_test.go',['TestSourceRenderedThumbnailsAndSHAKeyedCacheGC']),
('put_content_4mb_never_blocks_a_worker','scheduling_test.go',['TestSourcePutFourMiBNeverBlocksAWorker']),
('auto_tidy_toggle_is_root_only','edges_test.go',['TestSourceAutoTidyToggleRootOnly'])]
path=SRC/'crates/otto-design/src/http.rs';text=path.read_text();cases=[]
for name,gofile,tests in bindings:
 m=re.search(r'(?m)^    (?:async )?fn '+re.escape(name)+r'\(',text);assert m,name
 end=re.search(r'(?m)^    }(?:\n|$)',text[m.end():]);assert end
 body=text[m.start():m.end()+end.end()];line=text[:m.start()].count('\n')+1
 gt=(PKG/gofile).read_text();targets=[]
 for test in tests:
  gm=re.search(r'(?m)^func '+re.escape(test)+r'\(',gt);assert gm,test
  nxt=re.search(r'(?m)^func ',gt[gm.end():]);finish=len(gt) if nxt is None else gm.end()+nxt.start();gb=gt[gm.start():finish]
  targets.append({'file':str((PKG/gofile).relative_to(ROOT)),'test':test,'line':gt[:gm.start()].count('\n')+1,'body_sha256':sha(gb)})
 cases.append({'source_file':str(path.relative_to(SRC)),'source_test':name,'source_start':line,'source_end':line+body.count('\n')-1,'source_body_sha256':sha(body),'source_assertions':assertions(body,line),'go_case_links':targets,'status':'author_case_linked_pending_independent_expression_review'})
proof={'source_pin':'1f2ef5417569cd885d4768c34f10deca770c4b6d','scope':'Concrete base Design HTTP only. No brand/site export/import/assist routes, app mount or scheduler activation.','source_file_sha256':sha(text),'go_files':[{'file':str(p.relative_to(ROOT)),'sha256':sha(p.read_text())}for p in sorted(PKG.glob('*.go'))],'source_case_count':len(cases),'source_direct_assertion_inventory_sites':sum(len(c['source_assertions'])for c in cases),'count_caveat':'Original macro sites in loops/branches are not runtime assertion counts. Authored case links preserve source expressions for independent review; they do not prove every assertion has been ported equivalently. See PARITY.md for observed gates and explicit milestone limits.','source_cases':cases}
(PKG/'testdata/source.json').write_text(json.dumps(proof,indent=2,ensure_ascii=False)+'\n')
print('HTTP authored case links',len(cases),'source macro sites',proof['source_direct_assertion_inventory_sites'])
