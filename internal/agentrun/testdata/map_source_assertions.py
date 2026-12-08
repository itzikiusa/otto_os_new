#!/usr/bin/env python3
"""Authored per-assertion reconciliation; group references never satisfy a row."""
import hashlib,json,re
from pathlib import Path
BASE=Path(__file__).resolve().parents[3]
HERE=Path(__file__).resolve().parent
DATA=json.loads((HERE/'source-assertion-map.json').read_text())
CASES={t['source_test']:t for t in DATA['tests']}
GO={}
for path in (BASE/'internal/agentrun').glob('*_test.go'):
    lines=path.read_text().splitlines()
    matches=[(i,re.match(r'^func (\w+)\(',line).group(1)) for i,line in enumerate(lines) if re.match(r'^func (\w+)\(',line)]
    for n,(start,name) in enumerate(matches):GO[name]=(path,lines,start,matches[n+1][0] if n+1<len(matches) else len(lines))
def go(test,needle,occurrence=0):
    path,lines,start,end=GO[test]
    found=[i for i in range(start,end) if needle in lines[i]]
    if occurrence>=len(found):raise ValueError(f'missing Go assertion {test}: {needle}')
    line=found[occurrence]
    return {'path':str(path.relative_to(BASE)),'line':line+1,'test':test,'condition':lines[line].strip(),'sha256':hashlib.sha256(lines[line].strip().encode()).hexdigest()}
def case(name,refs,rationale):
    t=CASES[name]
    if len(refs)!=len(t['assertions']):raise ValueError(f'{name}: {len(refs)} refs vs {len(t["assertions"])} source assertions')
    t['go_case_refs']=list(dict.fromkeys(r['path']+':'+str(r['line']) for ref in refs if ref for r in (ref if isinstance(ref,list) else [ref])))
    for a,ref in zip(t['assertions'],refs):
        a['go_assertion_refs']=[] if ref is None else ref if isinstance(ref,list) else [ref]
        a['status']='missing' if ref is None else 'author-mapped-awaiting-review'
        a['missing_case']=ref is None
        a['rationale']=rationale if ref is not None else 'Exact asserted source behavior not yet reproduced; no grouped reference substitution.'
R='TestSourceResultPartialFileRetainedAndEmptyVerdictConsumed'
D='TestSourceResultDefaultPartialFileAndEndedOutcome'
V='TestSourceResultDefaultValidatesStructuredWrappedJSON'
P='TestSourceResultDeadlineAndStuckNeverDiscardHeldResult'
W='TestSourceWatchGuardHoldsOnlyPendingAndBounded'
case('incomplete_result_is_retained_until_a_valid_empty_verdict_arrives',[go(R,'if _, ok := TakeResultFile'),go(R,'if _, e := os.Stat(path); e != nil'),go(R,'if got, ok := TakeResultFile'),go(R,'if _, e := os.Stat(path); !os.IsNotExist')],'Same partial/empty verdict fixtures; accepted artifact is consumed and partial destinations remain.')
case('structured_file_without_transcript_fallback_rejects_partial_json',[go(D,'if _, ok := TakeResultFile'),go(D,'if got, ok := TakeResultFile')],'Default validation rejects a half-written JSON object and accepts its complete successor.')
case('a_result_written_before_the_process_ended_is_kept',[go(D,'out.Reason != Exited'),go(D,'out.Reason != SessionGone'),go(D,'if _, e := os.Stat(path); e != nil'),go(D,'if out.Errored()'),go(D,'if out.Errored()'),go(D,'if out.Errored()'),go(D,'if _, e := os.Stat(path); !os.IsNotExist')],'Combined Go terminal assertion checks successful state, exact raw result and session identity; separate partial/consumption checks retain source effects.')
case('unvalidated_result_accepts_wrapped_json_but_not_a_partial_write',[go(V,'if !ResultTextValid(s, nil)'),go(V,'if ResultTextValid(s, nil)')],'Parameterized Go inputs preserve the source bare/fenced/prose/array accepted and partial/blank/prose rejected cases.')
case('final_failure_keeps_the_session_unless_stopped',[go(P,'if !RetireAfterFinalFailure(Stopped)'),go(P,'if RetireAfterFinalFailure(r)')],'Manual stop alone retires the final failed session; source failure variants are all in the Go table.')
case('deadline_only_fires_on_a_quiet_agent',[go(P,'if DeadlineFires(idle, waiting, false)'),go(P,'if DeadlineFires(idle, waiting, false)'),go(P,'if !DeadlineFires(idle, waiting, false)'),go(P,'if !DeadlineFires(idle, waiting, false)')],'Go parameter tables retain both just-before thresholds and exact/max-duration quiet boundaries.')
case('deadline_never_discards_a_held_result',[go(P,'if DeadlineFires(idle, waiting, true)')]*2,'Held-result gate must preserve each explicit source duration input.')
case('superseded_has_a_stable_string_form',[go(P,'if !RetireAfterFinalFailure(Stopped)')],'The combined condition separately compares the stable superseded wire string.')
case('findings_file_held_while_async_children_pending',[go(W,'!= GuardHold'),go(W,'!= GuardAdopt {'),go(W,'!= GuardAdoptAfterCap'),go(W,'GuardDecisionFor(false')],'Exact pending, settled, capped and absent result decision branches.')
case('stuck_clock_suspended_while_out_file_exists',[go(P,'if !StuckFires(')]*3,'One Go OR condition preserves all three source stuck boundary predicates; each source assertion remains independently recorded.')
case('watch_for_result_wrapper_has_no_guard',[go(W,'if guard.PendingAware')]*2,'Combined Go default-guard assertion verifies both pending awareness disabled and no lens files.')
case('lens_progress_note_reads_like_the_design_row',[go(W,'LensProgressNote([]string'),go(W,'LensProgressNote(nil')],'Exact source progress-note strings including marks and separator spacing.')

A='TestSourceAssistSuccessStopsPollAndAppliesOnce'
B='TestSourceAssistStopNeverParsesOrAppliesAndClaimsAreGenerational'
C='TestSourceAssistParseLoadAndWrongClaimFailures'
E='TestSourceAssistDeadlineKillsAndDroppedJobStopsPreview'
case('success_applies_once_and_stops_the_live_poll',[go(A,'if out.Kind != AssistApplied')]*3+[go(A,'if !reflect.DeepEqual(d.live()'),go(A,'if !reflect.DeepEqual(kinds')],'Checks applied proposal, exact session, apply count, complete preview history and ordered state edges.')
case('stop_mid_turn_applies_nothing_and_stops_the_poll',[go(B,'if out.Kind != AssistStopped')]*3+[go(B,'if !reflect.DeepEqual(d.live()'),go(B,'if len(d.states)')],'Stopped outcome/session, zero parse/apply and no post-stop preview; exact running/stopped edges.')
case('parse_failure_applies_nothing_and_reports_the_error',[go(C,'if !errors.As(out.Err')]*2+[go(C,'if out.Kind != AssistFailed'),go(C,'if len(d.states)')],'Parse subtest preserves Invalid detail, session, zero apply and exact failure stage/text in state report.')
case('a_second_claim_while_busy_is_refused_and_stop_flags_only_the_holder',[go(B,'if slots.Stop("doc")'),go(B,'if slots.Claim("doc")'),go(B,'if other == nil'),go(B,'if !slots.Stop("doc")'),go(B,'if out.Kind != AssistStopped'),go(B,'if next == nil')],'Independent/busy claim admission, stop targets only held generation and successor starts unflagged.')
case('a_job_without_its_documents_claim_runs_nothing',[go(C,'if out.Kind != AssistFailed'),go(C,'if kind != "parse" && r.calls'),go(C,'if _, e := os.Stat(d.path)')],'Claim subtest checks Load-stage failure, no turn and destination never created.')
case('an_overrun_turn_is_killed_and_applies_nothing',[go(E,'if !drop && (out.Err')]*2+[go(E,'if !drop && (out.Kind'),go(E,'if d.applied.Load()')],'Deadline subtest preserves exact message/session, one kill of that session and zero apply.')
case('a_dropped_job_stops_its_live_poll',[go(E,'if !reflect.DeepEqual(d.live()'),go(E,'if d.applied.Load()')],'Dropped context case previewed actual edit, never applies, and invokes the shared post-job poll assertion.')
case('a_failed_load_never_starts_the_turn',[[go(C,'if out.Kind != AssistFailed'),go(C,'if kind == "load" && out.SessionID')],go(C,'if kind != "parse" && r.calls'),go(C,'if out.Kind != AssistFailed')],'Load subtest retains Load failure without a session, zero runner calls and zero apply.')
for helper in DATA.get('helper_assertions',[]):
    if helper['source_ref'].endswith(':246'):
        helper.update(go_assertion_refs=[go(B,'if !slots.Stop("doc")')],status='author-mapped-awaiting-review',missing_case=False,rationale='Source stopped-script helper checks that stopping the currently held document succeeds.')
    elif helper['source_ref'].endswith(':270'):
        helper.update(go_assertion_refs=[go('assertAssistPollStopped','if !reflect.DeepEqual(d.live(), before)')],status='author-mapped-awaiting-review',missing_case=False,rationale='Shared helper is invoked by successful, stopped and dropped cases; an actual later edit must produce no additional preview.')


F='TestSourceFanoutCompletionOrderIsolationAndSummary'
FP='TestSourceFanoutFailedAndPanickingReviewersAreIsolated'
FS='TestSourceFanoutQuorumFallbackAndSummaryOnlyRetry'
FE='TestSourceExactFailedReviewerWithTwoSurvivors'
FF='TestSourceExactSummaryFailureCases'
FQ='TestSourceExactCancellationAndBelowQuorumStates'
case('all_reviewers_ok_feed_the_summarizer_in_completion_order',[go(F,'if !reflect.DeepEqual(order'),go(F,'if out == nil'),go(F,'if out == nil'),go(F,'if len(got) != 2'),go(F,'if got := states[Slot{Kind: SummarizerSlot}')],'Controlled release barriers preserve completion order, value70, no error, and each exact state pair.')
case('one_failed_reviewer_is_isolated_and_reported',[go(FE,'if out.Summary.Value != 5'),go(FE,'if !reflect.DeepEqual(seen'),go(FE,'if len(failed)')],'Exact source three-slot values1/auth/4; only slots0,2 contribute and failed slot reports auth.')
case('a_panicking_reviewer_fails_only_its_own_slot',[go(FP,'if out.Summary.Value != 3'),go(FP,'if len(failed)')],'Panicking-source subcase retains survivor value3 and only failed slot state.')
case('a_failed_summarizer_falls_back_to_the_deterministic_result',[go(FF,'if out.Summary.Value != 5'),go(FF,'if out.Summary.Error == nil'),go(FF,'if len(states)')],'rate-limited subcase preserves exact fallback5 and Running/Failed(error) summary transitions.')
case('a_cancelled_run_never_starts_the_summarizer',[go(FQ,'if out != nil'),go(FQ,'if len(states[Slot{Kind: SummarizerSlot}])')],'Canceled subcase observes absent output and no emitted summary state, not merely a callback count.')
case('below_the_quorum_the_fallback_stands_in_without_a_summarizer',[go(FQ,'if out == nil'),go(FQ,'if out == nil'),go(FQ,'if len(states[Slot{Kind: SummarizerSlot}])'),go(FQ,'if len(failed)')],'Noncanceled source quorum2/value7/timeout subcase checks exact surviving fallback and failed reviewer states.')
case('at_the_quorum_the_summarizer_runs_and_its_failure_falls_back',[go(FF,'if out.Summary.Value != 5'),go(FF,'if out.Summary.Error == nil'),go(FF,'if len(states)')],'exited/quorum2 subcase preserves fallback5, exact error and summary states.')
case('summarizer_only_retry_reuses_the_reviewer_results',[go(FS,'if out.Summary.Value != 7 || out.Summary.Error == nil'),go(FS,'if retry.Value != 700'),go(FS,'if retry.Value != 700'),go(FS,'if slot.Kind != SummarizerSlot'),go(FS,'if (Slot{Kind: SummarizerSlot}).RetryIndex()'),go(FS,'if (Slot{Kind: SummarizerSlot}).RetryIndex()')],'Same retained reviewer results produce700; retry state callbacks are summary-only and retry indices remain distinct.')
RW='TestSourceRetryOnlyRequestedWriterRunsAgain'
RC='TestSourceRetryCapsAndWaitingCancellation'
RS='TestSourceExactRetryFailedWriterAndSummaryStates'
RU='TestSourceExactSummarizerUserAndAutomaticRetryStates'
case('a_user_retry_of_one_writer_reruns_only_that_slot',[go(RW,'if !reflect.DeepEqual(out'),go(RW,'if out == nil'),go(RW,'if out == nil'),go(RW,'if len(state)'),go(RW,'if len(healthy)'),go(RW,'if out == nil')],'Actual shared queue/barriers preserve both indexed values, healthy count1, retried count2, exact per-slot states/errors and closed slots.')
case('a_failed_writer_gives_up_when_its_stage_closes_and_the_summarizer_still_runs',[go(RS,'if !reflect.DeepEqual(done'),go(RS,'if canceled {',0),go(RS,'if summary.Value != 3'),go(RS,'if !reflect.DeepEqual(seen'),go(RS,'if len(failed)')],'Exact surviving slot0/value3, no cancellation and failed slot1/auth; summary sees only survivor.')
case('a_failed_summarizer_yields_the_deterministic_fallback',[go(RS,'if canceled {',1),go(RS,'if summary.Value != 7'),go(RS,'if summary.Error == nil'),go(RS,'if len(summaryStates)')],'Exact source2+5 fallback7, rate limited error and Running/Failed summary states.')
case('a_summarizer_retry_reruns_it_and_transient_errors_respawn_within_budget',[go(RU,'if summary.Value != 42'),go(RU,'if calls != 3'),go(RU,'if len(states)'),go(RU,'if !errors.Is(q.Request')],'Exercises actual retrying summarizer, preserving Running/user-retry/automatic-retry/Done sequence, error payload and closed-queue refusal.')
case('user_retries_are_capped_and_a_cancel_ends_a_waiting_slot',[go(RC,'if e == nil || e.Cancelled'),go(RC,'if failure == nil'),go(RC,'if failure == nil')],'Capped boom remains uncanceled; waiting cancellation returns canceled and exact Failed/Cancelled states.')
AR='TestSourceFenceFirstLanguageTrimmed'
case('first_block_of_the_language_trimmed',[go(AR,'if got, ok := ExtractFenced')]*5,'Each source raw/lang/expected fixture is retained as its own table row; first, trimmed, absent, empty and unclosed outcomes are all compared.')
ST='TestSourceStatGateReadsOnlyLengthOrMtimeChanges'
case('reads_only_when_len_or_mtime_changes',[go(ST,'got.Kind != FileMissing'),go(ST,'string(got.Bytes) != "one"'),go(ST,'got.Kind != FileUnchanged',0),go(ST,'string(got.Bytes) != "three"'),go(ST,'string(got.Bytes) != "THREE"'),go(ST,'got.Kind != FileTooLarge'),go(ST,'got.Kind != FileUnchanged',1)],'Actual private file mutations preserve missing/change/signature/cap outcomes; same-length newer mtime is explicit.')
BL='TestSourceBlockingReturnsValueAndReraisesPanic'
case('returns_the_value_and_reraises_panics',[go(BL,'if got := Blocking(func() int'),go(BL,'if recovered := recover()')],'Actual joined task returns4 and reraises exact boom panic; telemetry span remains separately pending, never certified by these two source assertions.')

RP='TestSourceReplyPreservesFormattingAndRejectsPartial'
RU='TestSourceReplyFilePolicyAndUniqueCleanup'
RO='TestSourceReplyTurnOptionsAndStrictProtocol'
case('reply_preserves_formatting_and_ignores_partial_or_empty_results',[go(RP,'if _, ok := DecodeReply'),go(RP,'if got, ok := DecodeReply')],'Exact source invalid payload table and preserved Markdown newlines.')
case('chat_only_answer_is_the_final_text_when_no_reply_file_was_written',[go(RP,'if got, ok := FinalReplyText',0),go(RP,'if got, ok := FinalReplyText',1),go(RP,'if _, ok := FinalReplyText'),go(RO,'if !opts.TranscriptFallback'),go(RO,'if opts.DoneFileValidator == nil')],'Exact native final text, empty refusal and real managed reply option constructor.')
case('reply_file_is_skipped_only_where_a_native_end_exists_and_prompts_are_on',[go(RU,'if !WantsReplyFile'),go(RU,'if WantsReplyFile') ,go(RU,'if WantsReplyFile'),go(RU,'if WantsReplyFile'),go(RO,'if chat.DoneFile != nil')],'Every source provider/prompt setting retained; actual chat options require native oracle without done file.')
case('each_turn_has_a_separate_result_and_cleans_up_only_its_own_directory',[go(RU,'if first.Path()'),go(RU,'if _, e := os.Stat(first.Path())'),go(RU,'if _, e := os.Stat(second.Path())')],'Actual independent private directories and only owned cleanup.')
case('recovery_default_turn_requires_a_complete_provider_independent_reply',[go(RO,'if opts.DoneFile == nil'),go(RO,'if opts.DoneFileValidator(bad)'),go(RO,'if !opts.DoneFileValidator'),go(RO,'if opts.QuietDone != nil')],'Original bad/valid reply inputs tested through constructor consumed by managed service; no silence completion.')
case('chat_turns_fall_back_to_native_text_while_engine_protocols_stay_strict',[go(RO,'if requiresValidatedResult(opts)'),go(RO,'if !requiresValidatedResult(engine)'),go(RO,'if requiresValidatedResult(TurnOptions{})')],'Same predicate used by actual oracle completion gate, actual source chat/engine/default options.')
TP='TestSourceTurnPolicySubmissionAndStrictResult'
case('strict_result_protocol_fails_missing_final_result_after_native_grace',[go(TP,'if got := gateValidatedResult(complete("partial reply"')],'Both source native completion reasons cannot bypass validated file requirement.')
case('strict_result_protocol_accepts_validated_file_without_changing_legacy_completion',[go(TP,'if got := gateValidatedResult(complete("[]"')],'Required+present and ordinary legacy completion accepted.')
case('normalize_ws_collapses_all_whitespace',[go(TP,'if normalizeWS(')],'Exact whitespace fixture and output.')
case('confirm_needle_samples_a_distinctive_slice',[go(TP,'if ConfirmNeedle(')]+[go(TP,'if needle == ""')]*3,'Exact distinctive slice properties independently covered by combined condition.')
case('submit_confirm_scales_with_live_sessions',[go(TP,'if got := SubmitConfirmFor')]*4,'Exact0/9/25/1000 source duration table.')
case('stall_trip_does_not_fire_during_handoff_linger',[go(TP,'if StallTripFires(phase')]*4,'Source four bounded handoff/idle/grace/bash phases all bypass stuck trip; phase countdown fields do not affect predicate.')
case('stall_trip_skipped_while_pending_children_progress',[go(TP,'if StallTripFires(Phase{Kind: PhaseSubagents')]*3,'Combined condition preserves children-progress quiet and stuck plus ordinary working-stuck cases.')
case('detects_injected_reminder_echo',[go(TP,'if !IsInjectedReminderEcho(echo)')]*3,'Same reminder signature combination and blank input; substantive reply negative fixture retained semantically.')

def refs(test,*needles):return [go(test,n) for n in needles]
case('prompt_boundary_keeps_a_reply_completed_before_confirmation',refs('TestSourceExactPromptBoundary','if s.UserTurns','if s.CompletedBeforeLastUser','if s.CompletedTurns !=','if s.CompletedTurns <=','if s.LastTurnText'),'Exact repeated source prompt boundaries and native completed reply preserved.')
C='TestSourceExactClaudeTailCorpus'
case('claude_tail_matches_whole_file_scan_across_ticks',refs(C,'if got := tail.Poll()','if got == nil || !reflect.DeepEqual(*got, want)','if got == nil || !reflect.DeepEqual(*got, want)','if tail.Offset()','if !reflect.DeepEqual(got.APIError','if got.APIError == nil','if got.CompletedTurns','if !reflect.DeepEqual(got.LastTurnText','if got.LastTurnText == nil','if !reflect.DeepEqual(got.LastUserText','if got.LastUserText == nil','if again := tail.Poll()'),'Exact source corpus/chunk sequence and outputs. Historical cross-crate helper equalities now compare shared single parser; explicit expected values remain independent; incremental and whole-file paths are distinct.')
# Select the final whole-file assertion separately from its per-chunk predecessor.
CASES['claude_tail_matches_whole_file_scan_across_ticks']['assertions'][2]['go_assertion_refs']=[go(C,'if got == nil || !reflect.DeepEqual(*got, want)',1)]
case('claude_tail_restarts_on_a_replaced_or_truncated_file',refs('TestSourceExactClaudeTailReplacement','if got := tail.Poll(); got == nil || got.CompletedTurns','if got := tail.Poll(); got == nil || !reflect.DeepEqual','if got == nil || !reflect.DeepEqual','if got.CompletedTurns','if tail.Poll()'),'Private inode replacement, shrink, removed destination and exact counts replay source fixtures.')
case('codex_tail_matches_whole_file_scan_across_ticks',refs('TestSourceExactCodexTailCorpus','if got == nil || !reflect.DeepEqual','if !got.TurnComplete','if got.LastAgentMessage','if got.LastEventOrdinal','if tail.AfterOrdinal'),'Exact source chunks, baseline2, all event shapes and Unicode partial bytes.')
PN='TestSourceExactPendingAndNotifications'
case('early_end_turn_with_pending_async_is_not_complete',refs(PN,'if len(scan.Pending) != 4','if scan.CompletedTurns','if !scan.TailIsAssistantEndTurn','if got := Verdict'),'Source four launched agents plus early parent end_turn is still working with four children.')
case('notification_clears_pending_one_by_one',refs(PN,'if len(s.Pending)','if len(s.Notified)','if s.TailIsAssistantEndTurn','if len(scan.Pending) != 0','if !scan.TailIsAssistantEndTurn','if len(scan.Notified)'),'Each source task completion reduces pending independently and wakes parent, final native end closes it.')
NW='TestSourceExactNotificationWakeAndToolShape'
case('notification_wakes_the_parent_so_tail_is_not_end_turn',refs(NW,'if scan.TailIsAssistantEndTurn','if len(scan.Pending)','if got := Verdict'),'Source user notification clears child but keeps parent open even with handoff.')
case('notification_embedded_in_tool_result_clears_pending',[go(NW,'if len(scan.Pending)',1),go(NW,'if scan.Notified')],'Source nested tool_result notification clears pending and records exact completed status.')
QB='TestSourceExactQueueBoundAndResumePending'
case('queue_operation_enqueue_after_end_turn_means_not_tail',refs(QB,'if scan.TailIsAssistantEndTurn','if !scan.TailEvidenceIsQueueOnly','if got := Verdict("claude", &scan, nil, str("handoff"), &clock, now,','if got := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add'),'Exact queue-only source tail and60s bound; no actual delivered notification required for bounded release.')
case('send_message_resume_reopens_pending',refs(QB,'if len(transcript.ScanClaude(base)','if len(scan.Pending) != 1','if _, ok := scan.Notified','if len(transcript.ScanClaude(resumed'),'Original completed→resumed→completed task fixture retained.')
BS='TestSourceExactBackgroundAndSidechain'
case('background_bash_counts_as_pending',refs(BS,'if len(scan.Pending)','if scan.Pending[0].Kind','if scan.Pending[0].Description'),'Source exact background ID/command produces Bash pending.')
case('legacy_sidechain_lines_never_count',refs(BS,'if scan.CompletedTurns','if scan.TailIsAssistantEndTurn','if len(transcript.ScanClaude'),'Sidechain completed text and async launch never influence parent scan.')
CM='TestSourceExactChildCompletionAndMemo'
case('completed_child_with_null_stop_reason_is_done',refs(CM,'if aa.Status','if aa.Description','if aa.FinishedAt','if zz.Status','if zz.Description','if zz.StartedAt'),'Exact source parent notifications override child null stop_reason; no-file child still visible without timestamp.')
case('cached_subagents_match_and_reread_only_changed_sidecars',[go(CM,'if cached := SubagentsCached',0),go(CM,'if byID["aa"]'),go(CM,'if byID["bb"]'),go(CM,'if cached := SubagentsCached',1)],'Source mutated memo sentinel proves unchanged sidecar not reread; new and rewritten sidecars update.')
BL='TestSourceExactBashLingerSetAndCompletion'
case('bash_only_pending_completes_after_linger_cap',[go(BL,'if v := Verdict("claude", &scan, nil, nil, &clock, now,',0),go(BL,'if clock.BashOnlySince != nil'),go(BL,'if v := Verdict("claude", &scan, nil, nil, &clock, now,',1),go(BL,'if started == nil'),go(BL,'if !reflect.DeepEqual(clock.BashOnlySince'),go(BL,'if v := Verdict("claude", &scan, nil, nil, &clock, later'),go(BL,'if clock.BashOnlySince == nil'),go(BL,'if !reflect.DeepEqual(clock.BashOnlyIDs'),go(BL,'if v := Verdict("claude", &scan, nil, handoff'),go(BL,'if v := Verdict("claude", &scan, nil, handoff')],'Source working→idle→wake same IDs→new pending set→cap, with both handoff and native final outputs.')
TS='TestSourceExactTaskStopAndBareID'
case('task_stop_result_clears_the_pending_background_id',refs(TS,'if len(scan.Pending)','if scan.Notified','if _, ok := scan.NotifiedAt','if !scan.TailIsAssistantEndTurn','if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now,','if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add','if s := transcript.ScanClaude'),'Exact source TaskStop payload, timestamp and ordinary retrieval negative control; native idle confirms within20s.')
CX='TestSourceExactCodexLatestAndAbort'
case('codex_task_complete_matches_latest_turn',refs(CX,'if !scan.TurnComplete','if scan.LastAgentMessage','if scan.LastEventOrdinal','if transcript.CodexLastOrdinal(rollout)','if transcript.CodexLastOrdinal("")','if v := Verdict("codex", nil, &scan, str("handoff"), &clock, now,','if v := Verdict("codex", nil, &scan, str("handoff"), &clock, now.Add'),'Exact source ordinals/latest task and oracle completion via CodexTaskComplete.')
case('codex_aborted_turn_then_new_turn_completes',[go(CX,'if scan.LatestTurn != nil'),go(CX,'if scan.AbortedAt'),go(CX,'if v := Verdict("codex", nil, &scan, nil'),go(CX,'if !scan.TurnComplete',1),go(CX,'if scan.LatestTurn == nil')],'Original abort becomes failure after grace; actual fresh T2 overrides aborted T1.')
CP='TestSourceExactCodexPriorAndPartial'
case('codex_task_complete_of_prior_turn_ignored',refs(CP,'if scan.TurnComplete','if scan.LatestTurn','if transcript.ScanCodex(stale'),'Exact baseline2 and late stale T0 completion cannot end new T1.')
case('partial_trailing_line_is_skipped',refs(CP,'if s.CompletedTurns','if !s.TailIsAssistantEndTurn'),'Exact malformed partial trailing JSON preserves preceding completed parent turn.')

EP='TestSourceExactBashClockPing'
case('bash_linger_clock_survives_a_user_ping',[go(EP,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now,'),go(EP,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(4'),go(EP,'if clock.BashOnlySince',0),go(EP,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(5'),go(EP,'if clock.BashOnlySince',1),go(EP,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(Bash')],'Actual source background/user ping/tool/final lines; exact first-clock continuity at4/5/15minutes.')
BH='TestSourceOracleBashClockSurvivesPingAndHandoffCap'
case('bash_linger_honors_the_handoff_cap',[go(BH,'OracleOptions{HandoffMTime: &old}); v.Kind'),go(BH,'OracleOptions{HandoffMTime: &old}); v.Phase')],'Source16min old handoff cannot grant fresh15min bash grace, absent handoff still governed by bash.')
HO='TestSourceOracleOpenHandoffQueueBoundAndCodexAbort'
# The source exact two-child count must be retained rather than claiming a generic one-child check equivalent.
MI='TestSourceOracleMissingHandoffGraceAndProviderAuthority'
case('done_file_missing_accepts_after_grace',[go(MI,'if v := Verdict("claude", &scan, nil, nil, &clock, now,'),go(MI,'if v := Verdict("claude", &scan, nil, nil, &clock, now.Add')],'Native nonempty final text after exact source90s grace, with identical completion reason.')
IA='TestSourceExactIdleMessageAndChildAnchors'
case('idle_confirm_keys_on_last_message_timestamp_not_file_mtime',[go(IA,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}'),go(IA,'if !reflect.DeepEqual(plus.LastMessageAt'),go(IA,'if v := Verdict("claude", &plus')],'Original attachment leaves last message timestamp unchanged and cannot extend idle confirmation.')
case('idle_confirm_resets_when_a_subagent_file_moves',[go(IA,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, opts)'),go(IA,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(IdleConfirm), opts)'),go(IA,'if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(2*IdleConfirm), opts)')],'Exact source1000→1010 child mtime mutation resets separate idle anchor.')
PS='TestSourceExactProgressStampAllBranches'
case('progress_stamp_includes_subagent_and_task_files',refs(PS,'if ProgressStamp(main, nil, nil)','if stamp == nil','if stamp.Before','if later := ProgressStamp','if ProgressStamp(main, &missing','if ProgressStamp(filepath.Join'),'Actual private main/subagent/task mtime maximum, metadata ignored, missing-dir and all-missing outcomes.')
LC='TestSourceCapEvictsOldestPhasesPreservesDecisions'
case('cap_evicts_only_phase_lines_oldest_first',[go(LC,'if len(logs)')]*2+[go(LC,'if !strings.Contains(joined')]*2+[go(LC,'if len(logs)'),go(LC,'if !strings.Contains(joined'),go(LC,'if !strings.Contains(joined'),go(LC,'if len(CapNodeLogs')],'Every original cap/head/tail/decision/oldest/newest/below-cap source field is explicit in combined conditions.')
MC='TestSourceCapCountsReplacedMarkersAndTinyCaps'
case('cap_enforces_the_cap_when_only_decisions_remain',[go(MC,'if len(logs) != 200')]*6+[go(MC,'if len(logs) > 200'),go(MC,'if marker+visible'),go(MC,'if marker+visible'),go(MC,'if len(mixed)'),go(MC,'if len(mixed)'),go(MC,'if _, ok := elidedCount(l)'),go(MC,'if len(tiny)')],'Exact source1000→1500 decision collapse counts/head49/tail851/999/1499; all mixed decisions and newest tiny entries preserved.')
case('cap_is_linear',[go('TestSourceCapLinearBound','if len(logs)')]*2,'Actual200k source mixed workload caps200 within2s; both source predicates are independent members of combined condition.')
PL='TestSourcePhaseLinesAndIdentity'
case('phase_lines_are_the_documented_texts',[go(PL,'if got := PhaseLine')]*9+[go(PL,'if phaseKey(Phase{Kind: PhaseIdleConfirming'),go(PL,'if phaseKey(Phase{Kind: PhaseSubagents')]+[go(PL,'if !IsPhaseLine')]*2,'Exact nine documented phase strings and source countdown/subagent identity plus phase/decision distinction.')
case('prompt_entered_matches_only_our_user_turn',[go(TP,'if !userTextHas(')]*3,'Actual source own/different/empty user text checks all explicit; nil unknown also rejected.')
ROOT='TestSourceExactInjectedTranscriptRoots'
case('transcript_path_follows_the_injected_transcript_roots',[go(ROOT,'if got := f.service.claudePath(row, cwd); got == nil || *got != expected',0),go(ROOT,'if got := f.service.claudePath(row, cwd); got == nil || *got != expected',1),go(ROOT,'if got := f.service.claudePath(row, cwd); got == nil || !strings.HasPrefix'),go(ROOT,'if f.service.claudePath(row, cwd) != nil',0),go(ROOT,'if f.service.claudePath(row, cwd) != nil',1)],'Actual manager/service roots, original encoded cwd, explicit roots beat account home, account fallback, unsupported/missingPSID absent.')
AU='TestManagedResumeAuthorityUsesPersistedOwner'
case('foreign_user_cannot_resume_live_or_persisted_session',[go(AU,'if !errors.As(e, &domain)')],'Both live and persisted-only source ownership checks use actual manager rows; source user/workspace table each retained.')
case('foreign_workspace_cannot_resume_live_or_persisted_session',[go(AU,'if !errors.As(e, &domain)')],'Same real table independently exercises foreign workspace in both lifecycle states.')
LE='TestSourceSessionLeasesHoldThroughCleanupAndPrune'
case('cancelled_resume_cleanup_finishes_before_successor_admission',[go(LE,'if next, e := acquireSessionLease(before'),go(LE,'if e != nil {',2)],'Source controlled cleanup channel keeps admission reserved until completion; released successor must obtain within1s.')
EXL='TestSourceExactLeaseIdentityCancellationAndRelease'
case('leases_share_one_lock_per_session_and_prune_when_released',[go(EXL,'if again != entry'),go(EXL,'if e == nil'),go(EXL,'if e != nil {',1),go(EXL,'if exists')],'Actual registry pointer identity while held/canceled waiters, independent-session admission and prune after final release.')
case('cancelled_admission_waiter_does_not_release_predecessor',[go(EXL,'if e == nil')]*2+[go(EXL,'if e != nil {',2)],'Two exact canceled waits retain predecessor token; explicit release permits bounded successor.')
FR='TestManagedFailedResumedTurnStaysOpenCreatedTurnRetires'
QC='TestManagedCanceledQueuedResumeNeverStopsPredecessor'
SC='TestManagedCanceledStartupJoinsBeforeReturn'
SR='TestManagedCanceledResumeStartupJoinsAndLeavesThreadResumable'
CC='TestManagedCancellationKillsCreatedAndSuspendsResumed'

TC='TestSourceExactTwoChildHandoffAndNonNative'
case('done_file_before_children_waits_then_linger_cap',[go(TC,'if v := Verdict("claude", &scan, nil, str("handoff text"), &clock, now,'),go(TC,'if v := Verdict("claude", &scan, nil, str("handoff text"), &clock, now.Add')],'Exact source two launched children/open parent and handoff text; count2 held until15min cap.')
case('other_providers_complete_on_handoff_only',[go(TC,'if v := Verdict("agy", nil, nil, str(" reply ")'),go(TC,'if v := Verdict("agy", nil, nil, nil')],'Exact source trimmed reply/native-unsupported provider and completion reason; no file keeps working.')
case('queued_tracked_resume_cancellation_does_not_stop_the_owner',[go(QC,'t.Fatalf("queued resume completed before cancellation'),go(QC,'if !f.manager.IsLive(first.SessionID)'),go(QC,'if r, e := acquireSessionLease(blocked')],'Actual managed waiter first blocks behind held source admission, cancellation leaves predecessor process and reservation intact.')
case('tracked_startup_cancellation_drains_created_and_resumed_cleanup',[[go(SC,'t.Fatalf("returned before joined startup'),go(SR,'t.Fatalf("resume returned before joined startup')],[go(SC,'if f.manager.LiveCount()'),go(SR,'if f.manager.IsLive(first.SessionID)')],[go(SC,'if held != 0'),go('assertManagedTurnReleased','if m.EngineTurnOpen')],[go(SC,'t.Fatal("startup cancellation not drained")'),go(SR,'t.Fatal("resume startup not joined")')],go('assertManagedTurnReleased','if e != nil')],'Source tracked owner/startup slots are represented by real Go joined call and manager turn hold/admission reservation; both created and resumed cancellation verified before return.')
case('cancellable_chat_wrapper_stops_its_resumed_turn_before_returning',[go(CC,'if e == nil'),go(CC,'if sid == ""'),go('assertManagedTurnReleased','if e != nil')],'Actual private PTY chat wrapper tests bothcreated/resumed; error/no live process/post-return bounded admission proof.')
case('failed_turn_releases_a_resumed_session_and_retires_only_its_own',[[go(FR,'if !f.manager.IsLive(first.SessionID)'),go(CC,'if row.Status != want')],go(FR,'if !f.manager.IsLive(first.SessionID)'),[go(FR,'if e != nil {',1),go('assertManagedTurnReleased','if e != nil')],go(FR,'if readErr != nil || createdRow.Status')],'Source failed and canceled variants independently retain resumed row(non-exited), ordinary failure stays live, both release bounded admission; created failure is retired.')
for name,test,needle in [('owner_can_resume_live_and_persisted_sessions',AU,'if e := f.service.RequireOwnedResume'),('absent_binding_retains_fresh_session_fallback','TestSourceAbsentAndMissingResumeAuthorityAndFreshFallback','if got.SessionID')]:
 t=CASES[name]
 if name.startswith('owner'):rs=[go(test,needle)]
 else:rs=[go(test,'if e := f.service.RequireOwnedResume',0),go(test,'if e := f.service.RequireOwnedResume',1),go(test,'if e != nil || got.SessionID')]
 t['go_case_refs']=[r['path']+':'+str(r['line']) for r in rs];t['go_case_assertions']=rs;t['status']='author-mapped-awaiting-review';t['missing_case']=False

# Independent review exposed that a cooperative synthetic hang did not prove
# kill-before-join. Preserve original assertions and add the real blocked proof.
for index,needle in [(2,'if r.killCount.Load()'),(3,'if d.parsed.Load()')]:
 CASES['an_overrun_turn_is_killed_and_applies_nothing']['assertions'][index]['go_assertion_refs'].append(go('TestReviewAssistKillPrecedesJoiningBlockedTurn',needle))
DATA['additional_lifecycle_regressions']=[{'test':name,'assertions':[go(name,n)for n in needles],'status':'owner-verified-awaiting-independent-recheck'}for name,needles in [('TestReviewAbsoluteDeadlineIncludesUncooperativeStartup',['if !bounded {','if result == nil','if ready.Load()','if !resumed && f.manager.LiveCount()']),('TestReviewAssistKillPrecedesJoiningBlockedTurn',['if !bounded {','if r.killCount.Load()','if d.parsed.Load()']),('TestReviewServiceCloseFencesAndJoinsLateStartup',['if !errors.Is(e, context.DeadlineExceeded)','if _, e := f.service.RunSessionTurnWith','t.Fatalf("Close returned before late ownership cleanup','if ready.Load()']),('TestReviewResumedAssistAbandonmentAndCapHaveDifferentOwnership',['if out.SessionID == nil','if out.Kind != AssistFailed','if out.Kind != AssistStopped']),('TestReviewAssistCapBeforeReadyOwnsLateStartupCleanup',['if !bounded {','if out.Kind != AssistFailed','if !errors.Is(e, context.DeadlineExceeded)','if ready.Load()','if !f.manager.IsLive'])]]

# Remaining entries stay explicitly missing until individually authored below.
for t in DATA['tests']:
    t.setdefault('go_case_refs',[])
DATA['totals']['mapped_assertions']=sum(not a['missing_case'] for t in DATA['tests'] for a in t['assertions'])+sum(not a['missing_case'] for a in DATA.get('helper_assertions',[]))
DATA['totals']['missing_assertions']=DATA['totals']['source_assertions']-DATA['totals']['mapped_assertions']
DATA['review_status']='author-mapped-awaiting-independent-review; no ledger certification'
DATA['pending_requirements']=[{'id':'telemetry-blocking-span','source':'crates/otto-agent-run/src/offload.rs','status':'pending-dependency','detail':'The Go telemetry leaf is authored and owner-tested; source server.blocking context binding/sink composition is still absent. Scheduling and return/panic assertions do not certify instrumentation.'},{'id':'independent-source-and-lifecycle-review','status':'pending-review','detail':'All source assertion mappings are authored candidates; no global parity ledger is changed.'}]
(HERE/'source-assertion-map.json').write_text(json.dumps(DATA,indent=2)+'\n')
print(json.dumps(DATA['totals']))
