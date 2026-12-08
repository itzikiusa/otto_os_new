"""Authored candidates, never a parity certification. Preserve all source rows."""
from pathlib import Path
import json,re,hashlib
ROOT=Path(__file__).resolve().parents[3]
p=ROOT/'docs/parity/telemetry-source.json';data=json.loads(p.read_text())
# A helper comparison is a single exact Go predicate exercised by six explicit
# source boundary calls; every original source expression remains a separate row.
maps={
 'dismissed_suggestions_and_daily_schedule_survive_restart':('TestSourceDismissedSuggestionsAndDailyScheduleSurviveRestart',[5,6,7]),
 'enable_persists_a_stable_first_analysis_deadline':('TestSourceEnablePersistsStableFirstAnalysisDeadline',[2,4,7]),
 'relative_config_arguments_cannot_claim_managed_ownership':('TestSourceRelativeConfigArgumentsCannotClaimManagedOwnership',None),
 'ownership_lock_excludes_concurrent_starts_and_releases_on_drop':('TestSourceOwnershipLockExcludesConcurrentStartsAndReleasesOnDrop',[1,3]),
 'copy_truncate_keeps_the_appender_writing_to_the_live_file':('TestSourceCopyTruncateKeepsAppenderWritingToLiveFile',[1,2,3,4,5,6,7]),
 'verified_digest_cache_is_keyed_by_file_identity':('TestSourceVerifiedDigestCacheIsKeyedByFileIdentity',None),
 'flush_waits_for_the_interval_and_wakes_only_when_urgent':('TestSourceFlushWaitsForIntervalAndWakesOnlyWhenUrgent',[0,1,1,1,1,1,1]),
 'resource_samples_collapse_to_bounded_per_minute_maxima':('TestSourceResourceSamplesCollapseToBoundedPerMinuteMaxima',None),
 'collector_exporter_stats_parse_failures_and_queue_depth':('TestSourceCollectorExporterStatsParseFailuresAndQueueDepth',None),
 'drain_settlement_never_claims_unconfirmed_exports':('TestSourceDrainSettlementNeverClaimsUnconfirmedExports',None),
 'consent_disable_clears_bounded_queue_without_starting_collector':('TestSourceConsentDisableClearsBoundedQueueWithoutStartingCollector',[0,1,3,4,5,7,8]),
 'otlp_is_standard_json_and_does_not_export_error_bodies':('TestSourceOTLPIsStandardJSONAndDoesNotExportErrorBodies',None),
 'cancelled_and_unset_spans_stay_distinguishable':('TestSourceCancelledAndUnsetSpansStayDistinguishable',[0,1,2,4,5,6,7,8]),
 'ranking_excludes_fast_high_volume_operations':('TestSourceRankingExcludesFastHighVolumeOperations',None),
 'ranking_uses_self_time_and_collapses_shared_traces':('TestSourceRankingUsesSelfTimeAndCollapsesSharedTraces',None),
 'slow_query_filters_before_limiting':('TestSourceSlowQueryFiltersBeforeLimiting',None),
 'trace_drilldown_is_bounded_by_the_trace_id_lookup':('TestSourceTraceDrilldownIsBoundedByTraceIDLookup',None),
 'canceled_pending_export_is_accounted_without_claiming_acceptance':('TestSourceCanceledPendingExportIsAccountedWithoutClaimingAcceptance',[1,3]),
 'cancelled_export_requeues_unsent_points':('TestSourceCancelledExportRequeuesUnsentPoints',None),
}
functions={}
for path in (ROOT/'internal/telemetrycollector').glob('*_test.go'):
 name=None
 for i,line in enumerate(path.read_text().splitlines(),1):
  m=re.match(r'func (\w+)\(',line)
  if m:name=m.group(1);functions[name]=[]
  if name and line.strip().startswith('if '):
   condition=line.strip();functions[name].append({'path':str(path.relative_to(ROOT)),'line':i,'test':name,'condition':condition,'sha256':hashlib.sha256(condition.encode()).hexdigest()})
count=0
for t in data['tests']:
 if t['name']not in maps:continue
 test,indices=maps[t['name']];refs=functions[test];indices=indices if indices is not None else list(range(len(refs)))
 assert len(indices)==len(t['assertions']),(test,len(indices),len(t['assertions']))
 t['status']='owner-verified-awaiting-independent-review';t['planned_go_file']=refs[0]['path'];t['planned_go_test']=test
 for a,index in zip(t['assertions'],indices):
  a['status']='owner-verified-awaiting-independent-review';a['go_assertion_refs']=[refs[index]];count+=1
  if t['name'].startswith('flush_waits'):
   a['mapping_note']='Original source tuple/boundary retained as explicit check call; helper predicate compares both due and mustWake.'
   source_index=t['assertions'].index(a)
   if source_index>0:
    calls=[(i,line.strip())for i,line in enumerate((ROOT/refs[0]['path']).read_text().splitlines(),1)if line.strip().startswith('check(')]
    line,text=calls[source_index-1]
    a['go_invocation_refs']=[{'path':refs[0]['path'],'line':line,'invocation':text,'sha256':hashlib.sha256(text.encode()).hexdigest()}]
stage3_names={'relative_config_arguments_cannot_claim_managed_ownership','ownership_lock_excludes_concurrent_starts_and_releases_on_drop','copy_truncate_keeps_the_appender_writing_to_the_live_file','verified_digest_cache_is_keyed_by_file_identity'}
phase2=data.setdefault('phase2',{})
phase2.update({'status':'bounded-core-owner-verified-awaiting-independent-review; no managed process or daemon integration','source_cases_authored':13,'source_assertions_authored':60,'constructor':'New(engine *usage.Engine, dataDir string, config telemetry.Config) (*Service,error)','lifecycle':'Borrowed engine; no autostart/process/download; Close fences/cancels owned transport and joins before engine teardown.','pending':['actual managed process fixtures and selected collector compatibility/delivery','usage background lease+schema execution+full OTLP delivery','sampling/native profile adapters','persisted analysis schedule/dismissals','separate sampling/export worker integration','root authorization/HTTP/daemon binding','all ignored original gates']})
data['phase3']={**data.get('phase3',{}),'status':'managed-runtime-and-owned-files-authored; coordinator private-native-component gates verified; full source startup and actual OTEL pending','selected_release':'0.163.2','explicit_known_recovery_versions':['0.162.0','0.163.2'],'owned_file_source_cases_authored':4,'owned_file_source_assertions_authored':16,'pure_scoped_evidence':{'command':'GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5 ./internal/telemetrycollector ./internal/processidentity -timeout 45s','collector_seconds':3.923,'processidentity':'cached PASS'},'native_fixture_compile_only':{'command':"GOMAXPROCS=2 dev/go test -p 2 -race -tags sqlite_fts5,otto_telemetry_native ./internal/telemetrycollector -run '^$' -timeout 20s",'seconds':1.438,'executed_native_cases':0},'native_gates':[{'source_case':t['name'],'assertions':t['assertion_count'],'status':'pending-coordinator-native-execution-and-source-integration'}for t in data['tests']if t['ignored']],'shared_recovery_helpers_pending':3,'notes':['No native enumeration/argv/signals/child or compiler fixture executed by author; injected readers and owned files only.','Actual configuration/exporter compatibility of selected0.163.2 is not established by official asset metadata.','Disabled startup recovery component fixture is not certification of full telemetry service startup binding.']}

data['phase3']['native_component_evidence']={'command':"GOMAXPROCS=2 dev/go test -p 2 -parallel 1 -count=1 -race -tags sqlite_fts5,otto_telemetry_native ./internal/telemetrycollector -run '^TestSourceNative' -timeout 90s",'seconds':2.799,'log':'reports/local/telemetry-native-process-gates.log','reported_by':'coordinator','scope':'Actual private C fixture ownership only; not real OTEL, full Service.Start or all five original ignored gates.'}
data['phase4']={**data.get('phase4',{}),'status':'first-core-start-export-worker-slices-authored-awaiting-independent-review; no native sampling/profile/HTTP/daemon binding','source_cases_added':2,'source_assertions_added':6,'constructor':'Start may return a nonnil Service with cancellation error; caller must Close that owner before usage teardown. New remains buffer-only.','intentional_delta':'Approved consent-epoch discard prevents delayed opt-out point cleanup refilling buffers, including after reenable; enabled cancellation still requeues. Observed RED0.447s then GREEN1.477s.','source_preservation':['captured ch.Exec schema under actual outer background lease retains foreground idle stamp; no ExecBackground seam','scheduled Analyze uses source foreground Engine reads','minimum drain11s/max25s, source backoffs and actual stats settlement unchanged'],'pending':['independent review of new startup/worker/partial-cleanup ownership','actual complete managed flush/delivery and selected0.163.2 compatibility','real second native sampling worker/profile adapters','all five ignored original gates beyond private component evidence','root auth/HTTP/server.blocking/daemon lifetime binding']}
p.write_text(json.dumps(data,indent=2)+'\n')
print(json.dumps({'cases':len(maps),'source_assertions':count,'status':'authored-not-certified'}))
