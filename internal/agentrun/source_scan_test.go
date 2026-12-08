package agentrun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Anonymized source line shapes; all fixtures remain in private temporary roots.
func srcJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		panic(e)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
func srcUser(ts, text string) string {
	return srcJSON(map[string]any{"type": "user", "timestamp": ts, "message": map[string]any{"role": "user", "content": text}})
}
func srcEnd(ts, text string) string {
	return srcJSON(map[string]any{"type": "assistant", "timestamp": ts, "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}})
}
func srcTool(ts string) string {
	return srcJSON(map[string]any{"type": "assistant", "timestamp": ts, "message": map[string]any{"role": "assistant", "stop_reason": "tool_use", "content": []any{map[string]any{"type": "text", "text": "reading"}}}})
}
func srcResult(ts string, result any, content string) string {
	return srcJSON(map[string]any{"type": "user", "timestamp": ts, "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "content": content}}}, "toolUseResult": result})
}
func srcLaunch(ts, id, desc string) string {
	return srcResult(ts, map[string]any{"isAsync": true, "status": "async_launched", "agentId": id, "description": desc}, "Async agent launched successfully")
}
func srcBackground(ts, id, cmd string) string {
	return srcResult(ts, map[string]any{"backgroundTaskId": id, "command": cmd}, "Command running in background with ID: "+id)
}
func srcResume(ts, id string) string {
	return srcResult(ts, map[string]any{"success": true, "message": "ok", "pin": false, "resumedAgentId": id}, "Message delivered")
}
func srcNotification(id, status string) string {
	return fmt.Sprintf("<task-notification><task-id>%s</task-id><tool-use-id>tu_%s</tool-use-id><output-file>/tmp/tasks/%s.output</output-file><status>%s</status></task-notification>", id, id, id, status)
}
func srcNotify(ts, id, status string) string { return srcUser(ts, srcNotification(id, status)) }
func srcNotifyTool(ts, id, status string) string {
	return srcResult(ts, nil, srcNotification(id, status))
}
func srcQueue(ts, op, id, status string) string {
	return srcJSON(map[string]any{"type": "queue-operation", "timestamp": ts, "operation": op, "content": srcNotification(id, status)})
}
func srcSide(ts, text string) string {
	var v map[string]any
	_ = json.Unmarshal([]byte(srcEnd(ts, text)), &v)
	v["isSidechain"] = true
	return srcJSON(v)
}
func srcCodex(ordinal uint64, ts, payload string) string {
	return srcJSON(map[string]any{"timestamp": ts, "ordinal": ordinal, "type": "event_msg", "payload": json.RawMessage(payload)})
}
func srcLines(lines ...string) string { return strings.Join(lines, "\n") + "\n" }
func srcWrite(t *testing.T, path, text string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(text), 0600); e != nil {
		t.Fatal(e)
	}
}
func srcScanCorpus() []string {
	return []string{
		srcUser("2026-09-12T08:00:00Z", "go"), srcTool("2026-09-12T08:00:01Z"), srcLaunch("2026-09-12T08:00:02Z", "aa", "Sweep chunk é✓"), srcBackground("2026-09-12T08:00:03Z", "bb", "cargo test"), srcSide("2026-09-12T08:00:04Z", "child done"), srcEnd("2026-09-12T08:00:05Z", "waiting on aa"), srcQueue("2026-09-12T08:00:06Z", "enqueue", "aa", "completed"), srcNotify("2026-09-12T08:00:07Z", "aa", "completed"), srcResult("2026-09-12T08:00:08Z", map[string]any{"message": "Successfully stopped task: bb (cargo test)", "task_id": "bb", "task_type": "local_bash"}, "stopped"), srcResume("2026-09-12T08:00:09Z", "aa"), srcNotifyTool("2026-09-12T08:00:10Z", "aa", "failed"), "", "not json at all",
		`{"type":"assistant","isApiErrorMessage":true,"timestamp":"2026-09-12T08:00:11Z","message":{"role":"assistant","content":[{"type":"text","text":"  API Error: 529  "}]}}`,
		`{"type":"assistant","isApiErrorMessage":true,"message":{"role":"assistant","content":[{"type":"text","text":"second error"}]}}`, srcEnd("2026-09-12T08:00:12Z", "final answer"), srcQueue("2026-09-12T08:00:13Z", "remove", "zz", "completed"),
	}
}
func TestSourceExactPromptBoundary(t *testing.T) {
	s := transcript.ScanClaude(srcLines(srcUser("", "repeat this"), srcEnd("", "old"), srcUser("", "repeat this"), srcEnd("", "new")))
	if s.UserTurns != 2 {
		t.Fatal(s)
	}
	if s.CompletedBeforeLastUser != 1 {
		t.Fatal(s)
	}
	if s.CompletedTurns != 2 {
		t.Fatal(s)
	}
	if s.CompletedTurns <= s.CompletedBeforeLastUser {
		t.Fatal(s)
	}
	if s.LastTurnText == nil || *s.LastTurnText != "new" {
		t.Fatal(s)
	}
}
func TestSourceExactClaudeTailCorpus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	srcWrite(t, path, "")
	whole := srcLines(srcScanCorpus()...) + srcEnd("2026-09-12T08:00:14Z", "tail")
	data := []byte(whole)
	tail := transcript.NewClaudeTail(path)
	if got := tail.Poll(); got == nil || !reflect.DeepEqual(*got, transcript.ScanClaude("")) {
		t.Fatal(got)
	}
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	steps := []int{1, 7, 64, 3, 200, 13, 999, 5, 4096}
	for at, k := 0, 0; at < len(data); k++ {
		end := min(at+steps[k%len(steps)], len(data))
		if _, e := f.Write(data[at:end]); e != nil {
			t.Fatal(e)
		}
		at = end
		if k%2 == 1 && at < len(data) {
			continue
		}
		got := tail.Poll()
		want := transcript.ScanClaude(transcript.LossyUTF8(data[:at]))
		if got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("byte %d: %#v != %#v", at, got, want)
		}
	}
	got := tail.Poll()
	want := transcript.ScanClaude(whole)
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatal(got, want)
	}
	if tail.Offset() != uint64(len(data)) {
		t.Fatal(tail.Offset())
	}
	// The shared parser is the sole oracle; explicit outputs below retain the old independent helper assertions.
	if !reflect.DeepEqual(got.APIError, transcript.ScanClaude(whole).APIError) {
		t.Fatal(got)
	}
	if got.APIError == nil || *got.APIError != "API Error: 529" {
		t.Fatal(got)
	}
	if got.CompletedTurns != transcript.ScanClaude(whole).CompletedTurns {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(got.LastTurnText, transcript.ScanClaude(whole).LastTurnText) {
		t.Fatal(got)
	}
	if got.LastTurnText == nil || *got.LastTurnText != "tail" {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(got.LastUserText, transcript.ScanClaude(whole).LastUserText) {
		t.Fatal(got)
	}
	if got.LastUserText == nil {
		t.Fatal(got)
	}
	if again := tail.Poll(); again == nil || !reflect.DeepEqual(*again, want) {
		t.Fatal(again)
	}
}
func TestSourceExactClaudeTailReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	first := srcLines(srcUser("2026-09-12T08:00:00Z", "go"), srcEnd("2026-09-12T08:00:01Z", "one"))
	srcWrite(t, path, first)
	tail := transcript.NewClaudeTail(path)
	if got := tail.Poll(); got == nil || got.CompletedTurns != 1 {
		t.Fatal(got)
	}
	short := srcLines(srcEnd("2026-09-12T08:00:02Z", "x"))
	srcWrite(t, path, short)
	if got := tail.Poll(); got == nil || !reflect.DeepEqual(*got, transcript.ScanClaude(short)) {
		t.Fatal(got)
	}
	other := filepath.Join(dir, "o.jsonl")
	longer := first + srcLines(srcEnd("2026-09-12T08:00:03Z", "three"))
	srcWrite(t, other, longer)
	if e := os.Rename(other, path); e != nil {
		t.Fatal(e)
	}
	got := tail.Poll()
	if got == nil || !reflect.DeepEqual(*got, transcript.ScanClaude(longer)) {
		t.Fatal(got)
	}
	if got.CompletedTurns != 2 {
		t.Fatal(got)
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if tail.Poll() != nil {
		t.Fatal("missing transcript retained")
	}
}
func TestSourceExactCodexTailCorpus(t *testing.T) {
	lines := []string{srcCodex(1, "2026-09-12T08:00:00Z", `{"type":"task_started","turn_id":"t0"}`), srcCodex(2, "2026-09-12T08:00:01Z", `{"type":"task_complete","turn_id":"t0","last_agent_message":"old"}`), srcCodex(3, "2026-09-12T08:00:02Z", `{"type":"task_started","turn_id":"t1"}`), srcCodex(4, "2026-09-12T08:00:03Z", `{"type":"turn_aborted","turn_id":"t1"}`), "garbage", srcCodex(5, "2026-09-12T08:00:04Z", `{"type":"task_started","turn_id":"t2"}`), srcCodex(6, "2026-09-12T08:00:05Z", `{"type":"task_complete","turn_id":"t2","last_agent_message":"new ✓"}`)}
	data := []byte(srcLines(lines...))
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	srcWrite(t, path, "")
	tail := transcript.NewCodexTail(path, 2)
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	steps := []int{5, 50, 1, 170, 9, 400, 3, 10000}
	for at, k := 0, 0; at < len(data); k++ {
		end := min(at+steps[k%len(steps)], len(data))
		if _, e := f.Write(data[at:end]); e != nil {
			t.Fatal(e)
		}
		at = end
		got := tail.Poll()
		want := transcript.ScanCodex(transcript.LossyUTF8(data[:at]), 2)
		if got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("byte %d: %#v != %#v", at, got, want)
		}
	}
	got := tail.Poll()
	if !got.TurnComplete {
		t.Fatal(got)
	}
	if got.LastAgentMessage == nil || *got.LastAgentMessage != "new ✓" {
		t.Fatal(got)
	}
	if got.LastEventOrdinal != 6 {
		t.Fatal(got)
	}
	if tail.AfterOrdinal() != 2 {
		t.Fatal(tail.AfterOrdinal())
	}
}
func TestSourceExactPendingAndNotifications(t *testing.T) {
	ids := []string{"aa", "ab", "ac", "ad"}
	lines := []string{}
	for i, id := range ids {
		lines = append(lines, srcLaunch(fmt.Sprintf("2026-09-12T08:07:%02dZ", 17+i), id, "Sweep diff chunk"))
	}
	lines = append(lines, srcEnd("2026-09-12T08:12:30Z", "My own pass is complete. Waiting on the four sweep agents"))
	scan := transcript.ScanClaude(srcLines(lines...))
	if len(scan.Pending) != 4 {
		t.Fatal(scan)
	}
	if scan.CompletedTurns != 1 {
		t.Fatal(scan)
	}
	if !scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	var clock OracleClock
	now := time.Now()
	if got := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{}); got.Kind != VerdictWorking || got.Phase != (Phase{Kind: PhaseSubagents, Running: 4}) {
		t.Fatal(got)
	}
	for i, id := range ids {
		lines = append(lines, srcNotify(fmt.Sprintf("2026-09-12T08:1%d:00Z", i), id, "completed"))
		s := transcript.ScanClaude(srcLines(lines...))
		if len(s.Pending) != 3-i {
			t.Fatal(s)
		}
		if len(s.Notified) != i+1 {
			t.Fatal(s)
		}
		if s.TailIsAssistantEndTurn {
			t.Fatal(s)
		}
		lines = append(lines, srcEnd(fmt.Sprintf("2026-09-12T08:1%d:05Z", i), "chunk came back"))
	}
	scan = transcript.ScanClaude(srcLines(lines...))
	if len(scan.Pending) != 0 {
		t.Fatal(scan)
	}
	if !scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	if len(scan.Notified) != 4 {
		t.Fatal(scan)
	}
}
func TestSourceExactNotificationWakeAndToolShape(t *testing.T) {
	scan := transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "Sweep"), srcEnd("2026-09-12T08:12:30Z", "waiting"), srcNotify("2026-09-12T08:12:32Z", "aa", "completed")))
	if scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	if len(scan.Pending) != 0 {
		t.Fatal(scan)
	}
	var clock OracleClock
	if got := Verdict("claude", &scan, nil, str("done"), &clock, time.Now(), OracleOptions{}); got.Kind != VerdictWorking || got.Phase != (Phase{Kind: PhaseHandoffWrittenWaiting}) {
		t.Fatal(got)
	}
	scan = transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "ac", "Sweep"), srcNotifyTool("2026-09-12T08:16:05Z", "ac", "completed")))
	if len(scan.Pending) != 0 {
		t.Fatal(scan)
	}
	if scan.Notified["ac"] != "completed" {
		t.Fatal(scan)
	}
}
func TestSourceExactQueueBoundAndResumePending(t *testing.T) {
	scan := transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "Sweep"), srcEnd("2026-09-12T08:12:30Z", "waiting"), srcQueue("2026-09-12T08:12:31Z", "enqueue", "aa", "completed")))
	if scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	if !scan.TailEvidenceIsQueueOnly {
		t.Fatal(scan)
	}
	var clock OracleClock
	now := time.Now()
	if got := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); got.Kind != VerdictWorking || got.Phase.Kind != PhaseHandoffWrittenWaiting {
		t.Fatal(got)
	}
	if got := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(QueueOnlyBound+time.Second), OracleOptions{}); got.Kind != VerdictWorking || got.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(got)
	}
	base := srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "Sweep"), srcNotify("2026-09-12T08:12:32Z", "aa", "completed"))
	if len(transcript.ScanClaude(base).Pending) != 0 {
		t.Fatal("not done")
	}
	resumed := base + srcLines(srcResume("2026-09-12T08:13:00Z", "aa"))
	scan = transcript.ScanClaude(resumed)
	if len(scan.Pending) != 1 {
		t.Fatal(scan)
	}
	if _, ok := scan.Notified["aa"]; ok {
		t.Fatal(scan)
	}
	if len(transcript.ScanClaude(resumed+srcLines(srcNotify("2026-09-12T08:14:00Z", "aa", "completed"))).Pending) != 0 {
		t.Fatal("not done again")
	}
}
func TestSourceExactBackgroundAndSidechain(t *testing.T) {
	scan := transcript.ScanClaude(srcLines(srcBackground("2026-09-12T08:07:17Z", "b5gvqf675", "npm run dev")))
	if len(scan.Pending) != 1 {
		t.Fatal(scan)
	}
	if scan.Pending[0].Kind != transcript.TaskBash {
		t.Fatal(scan)
	}
	if scan.Pending[0].Description != "npm run dev" {
		t.Fatal(scan)
	}
	scan = transcript.ScanClaude(srcLines(srcSide("2026-09-12T08:00:00Z", "child reply"), srcTool("2026-09-12T08:00:01Z")))
	if scan.CompletedTurns != 0 {
		t.Fatal(scan)
	}
	if scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	if len(transcript.ScanClaude(`{"isSidechain":true,"type":"user","timestamp":"2026-09-12T08:00:02Z","message":{"role":"user","content":"x"},"toolUseResult":{"status":"async_launched","agentId":"gc","description":"grandchild"}}`).Pending) != 0 {
		t.Fatal("sidechain launch counted")
	}
}

func TestSourceExactChildCompletionAndMemo(t *testing.T) {
	dir := t.TempDir()
	subs := filepath.Join(dir, "sess-1", "subagents")
	if e := os.MkdirAll(subs, 0700); e != nil {
		t.Fatal(e)
	}
	srcWrite(t, filepath.Join(subs, "agent-aa.meta.json"), `{"agentType":"general","description":"Sweep diff chunk aa","toolUseId":"tu_aa","spawnDepth":1}`)
	srcWrite(t, filepath.Join(subs, "agent-aa.jsonl"), `{"message":{"role":"assistant","stop_reason":null,"content":[{"type":"text","text":"…"}]}}`)
	scan := transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "Sweep diff chunk aa"), srcLaunch("2026-09-12T08:07:18Z", "zz", "Sweep with no files at all"), srcNotify("2026-09-12T08:12:32Z", "aa", "completed")))
	got := Subagents(dir, "sess-1", &scan)
	byID := map[string]SubagentInfo{}
	for _, v := range got {
		byID[v.ID] = v
	}
	aa, zz := byID["aa"], byID["zz"]
	if aa.Status != SubagentDone {
		t.Fatal(got)
	}
	if aa.Description != "Sweep diff chunk aa" {
		t.Fatal(got)
	}
	if aa.FinishedAt == nil {
		t.Fatal(got)
	}
	if zz.Status != SubagentRunning {
		t.Fatal(got)
	}
	if zz.Description != "Sweep with no files at all" {
		t.Fatal(got)
	}
	if zz.StartedAt != nil {
		t.Fatal(got)
	}
	dir = t.TempDir()
	subs = filepath.Join(dir, "sess-2", "subagents")
	if e := os.MkdirAll(subs, 0700); e != nil {
		t.Fatal(e)
	}
	srcWrite(t, filepath.Join(subs, "agent-aa.meta.json"), `{"description":"first"}`)
	scan = transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "launch aa"), srcLaunch("2026-09-12T08:07:18Z", "bb", "launch bb")))
	var cache SubagentMetaCache
	if cached := SubagentsCached(dir, "sess-2", &scan, &cache); !reflect.DeepEqual(cached, Subagents(dir, "sess-2", &scan)) {
		t.Fatal(cached)
	}
	memo := cache.files["aa"]
	memo.description = str("memo")
	cache.files["aa"] = memo
	srcWrite(t, filepath.Join(subs, "agent-bb.meta.json"), `{"description":"second"}`)
	got = SubagentsCached(dir, "sess-2", &scan, &cache)
	byID = map[string]SubagentInfo{}
	for _, v := range got {
		byID[v.ID] = v
	}
	if byID["aa"].Description != "memo" {
		t.Fatal(got)
	}
	if byID["bb"].Description != "second" {
		t.Fatal(got)
	}
	srcWrite(t, filepath.Join(subs, "agent-aa.meta.json"), `{"description":"first, edited"}`)
	if cached := SubagentsCached(dir, "sess-2", &scan, &cache); !reflect.DeepEqual(cached, Subagents(dir, "sess-2", &scan)) {
		t.Fatal(cached)
	}
}
func TestSourceExactBashLingerSetAndCompletion(t *testing.T) {
	working := srcLines(srcBackground("2026-09-12T08:00:00Z", "b5", "npm run dev"), srcTool("2026-09-12T08:20:00Z"))
	scan := transcript.ScanClaude(working)
	var clock OracleClock
	now := time.Now()
	if v := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{}); v.Kind != VerdictWorking || v.Phase != (Phase{Kind: PhaseSubagents, Running: 1}) {
		t.Fatal(v)
	}
	if clock.BashOnlySince != nil {
		t.Fatal(clock)
	}
	idle := working + srcLines(srcEnd("2026-09-12T08:21:00Z", "all done"))
	scan = transcript.ScanClaude(idle)
	if v := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{}); v.Phase.Kind != PhaseBashLinger || v.Phase.Pending != 1 {
		t.Fatal(v)
	}
	started := clock.BashOnlySince
	if started == nil {
		t.Fatal(clock)
	}
	woken := idle + srcLines(srcNotify("2026-09-12T08:22:00Z", "other", "completed"))
	wakeScan := transcript.ScanClaude(woken)
	Verdict("claude", &wakeScan, nil, nil, &clock, now, OracleOptions{})
	if !reflect.DeepEqual(clock.BashOnlySince, started) {
		t.Fatal(clock)
	}
	relaunched := woken + srcLines(srcBackground("2026-09-12T08:23:00Z", "b6", "npm run watch"), srcEnd("2026-09-12T08:24:00Z", "still done"))
	scan = transcript.ScanClaude(relaunched)
	later := now.Add(300 * time.Second)
	if v := Verdict("claude", &scan, nil, nil, &clock, later, OracleOptions{}); v.Phase.Kind != PhaseBashLinger || v.Phase.Pending != 2 {
		t.Fatal(v)
	}
	if clock.BashOnlySince == nil || !clock.BashOnlySince.Equal(later) {
		t.Fatal(clock)
	}
	if !reflect.DeepEqual(clock.BashOnlyIDs, []string{"b5", "b6"}) {
		t.Fatal(clock)
	}
	for _, handoff := range []*string{nil, str("handoff")} {
		clock = OracleClock{}
		scan = transcript.ScanClaude(idle)
		Verdict("claude", &scan, nil, handoff, &clock, now, OracleOptions{})
		want := "all done"
		if handoff != nil {
			want = *handoff
		}
		if v := Verdict("claude", &scan, nil, handoff, &clock, now.Add(BashLingerCap+time.Second), OracleOptions{}); v.Kind != VerdictComplete || v.Text != want || v.Via != BashLingerComplete {
			t.Fatal(v)
		}
	}
}
func TestSourceExactTaskStopAndBareID(t *testing.T) {
	stop := srcResult("2026-09-14T14:39:42Z", map[string]any{"message": "Successfully stopped task: bzrspf8cu (docker info)", "task_id": "bzrspf8cu", "task_type": "local_bash", "command": "docker info"}, `{"message":"Successfully stopped task: bzrspf8cu (docker info)"}`)
	scan := transcript.ScanClaude(srcLines(srcBackground("2026-09-14T14:39:39Z", "bzrspf8cu", "docker info"), stop, srcTool("2026-09-14T14:45:00Z"), srcEnd("2026-09-14T14:53:42Z", "Step complete. Handoff written.")))
	if len(scan.Pending) != 0 {
		t.Fatal(scan)
	}
	if scan.Notified["bzrspf8cu"] != "stopped" {
		t.Fatal(scan)
	}
	if _, ok := scan.NotifiedAt["bzrspf8cu"]; !ok {
		t.Fatal(scan)
	}
	if !scan.TailIsAssistantEndTurn {
		t.Fatal(scan)
	}
	var clock OracleClock
	now := time.Now()
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(IdleConfirm+time.Second), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff" || v.Via != HandoffAndIdleTurn {
		t.Fatal(v)
	}
	bare := `{"type":"user","timestamp":"2026-09-14T14:40:00Z","message":{"role":"user","content":"x"},"toolUseResult":{"task_id":"bzrspf8cu","retrieval_status":"success"}}`
	if s := transcript.ScanClaude(srcLines(srcBackground("2026-09-14T14:39:39Z", "bzrspf8cu", "docker info"), bare)); len(s.Pending) != 1 {
		t.Fatal(s)
	}
}
func TestSourceExactCodexLatestAndAbort(t *testing.T) {
	rollout := srcLines(srcCodex(10, "2026-09-12T08:00:00Z", `{"type":"task_started","turn_id":"T1"}`), srcCodex(20, "2026-09-12T08:05:00Z", `{"type":"task_complete","turn_id":"T1","last_agent_message":"all done"}`))
	scan := transcript.ScanCodex(rollout, 0)
	if !scan.TurnComplete {
		t.Fatal(scan)
	}
	if scan.LastAgentMessage == nil || *scan.LastAgentMessage != "all done" {
		t.Fatal(scan)
	}
	if scan.LastEventOrdinal != 20 {
		t.Fatal(scan)
	}
	if transcript.CodexLastOrdinal(rollout) != 20 {
		t.Fatal("last ordinal")
	}
	if transcript.CodexLastOrdinal("") != 0 {
		t.Fatal("empty ordinal")
	}
	var clock OracleClock
	now := time.Now()
	if v := Verdict("codex", nil, &scan, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	if v := Verdict("codex", nil, &scan, str("handoff"), &clock, now.Add(IdleConfirm), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff" || v.Via != CodexTaskComplete {
		t.Fatal(v)
	}
	aborted := srcLines(srcCodex(10, "2026-09-12T08:00:00Z", `{"type":"task_started","turn_id":"T1"}`), srcCodex(11, "2026-09-12T08:01:00Z", `{"type":"turn_aborted","turn_id":"T1"}`))
	scan = transcript.ScanCodex(aborted, 0)
	if scan.LatestTurn != nil {
		t.Fatal(scan)
	}
	if scan.AbortedAt == nil {
		t.Fatal(scan)
	}
	clock = OracleClock{}
	Verdict("codex", nil, &scan, nil, &clock, now, OracleOptions{})
	if v := Verdict("codex", nil, &scan, nil, &clock, now.Add(HandoffMissingGrace), OracleOptions{}); v.Kind != VerdictFailed || v.Error != "codex turn aborted" {
		t.Fatal(v)
	}
	restarted := aborted + srcLines(srcCodex(12, "2026-09-12T08:02:00Z", `{"type":"task_started","turn_id":"T2"}`), srcCodex(13, "2026-09-12T08:03:00Z", `{"type":"task_complete","turn_id":"T2","last_agent_message":"second"}`))
	scan = transcript.ScanCodex(restarted, 0)
	if !scan.TurnComplete {
		t.Fatal(scan)
	}
	if scan.LatestTurn == nil || *scan.LatestTurn != "T2" {
		t.Fatal(scan)
	}
}
func TestSourceExactCodexPriorAndPartial(t *testing.T) {
	rollout := srcLines(srcCodex(1, "2026-09-12T07:00:00Z", `{"type":"task_started","turn_id":"T0"}`), srcCodex(2, "2026-09-12T07:01:00Z", `{"type":"task_complete","turn_id":"T0","last_agent_message":"old"}`), srcCodex(3, "2026-09-12T08:00:00Z", `{"type":"task_started","turn_id":"T1"}`))
	scan := transcript.ScanCodex(rollout, 2)
	if scan.TurnComplete {
		t.Fatal(scan)
	}
	if scan.LatestTurn == nil || *scan.LatestTurn != "T1" {
		t.Fatal(scan)
	}
	stale := rollout + srcLines(srcCodex(4, "2026-09-12T08:00:10Z", `{"type":"task_complete","turn_id":"T0","last_agent_message":"old"}`))
	if transcript.ScanCodex(stale, 2).TurnComplete {
		t.Fatal("stale completed")
	}
	partial := srcLines(srcEnd("2026-09-12T08:16:42Z", "done")) + `{"type":"assistant","timestamp":"2026-09-12T08:16:`
	s := transcript.ScanClaude(partial)
	if s.CompletedTurns != 1 {
		t.Fatal(s)
	}
	if !s.TailIsAssistantEndTurn {
		t.Fatal(s)
	}
}
