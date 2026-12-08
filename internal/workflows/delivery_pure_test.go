package workflows

import (
	"encoding/json"
	"otto/internal/channelmodel"
	"strings"
	"testing"
)

func TestSourceWorkflowDeliveryOriginalSummaryAssertions(t *testing.T) {
	t.Parallel()
	wf := Workflow{ID: "w", WorkspaceID: "ws", Name: "Write tests", Graph: Graph{Nodes: []Node{{ID: "a", Kind: "agent_prompt"}, {ID: "b", Kind: "review_run"}}}}
	ms := uint64(10)
	attempt := uint32(1)
	states := []NodeRunState{{NodeID: "a", Status: NodeSuccess, Output: json.RawMessage(`{"reply":"implemented the tests"}`), DurationMS: &ms, Attempts: &attempt}, {NodeID: "b", Status: NodeSuccess, Output: json.RawMessage(`{"score":92,"passed":true}`), DurationMS: &ms, Attempts: &attempt}}
	pack := "pack1"
	brief, full := BuildWorkflowRunSummary(wf, states, RunSuccess, &pack)
	for _, part := range []string{"Write tests", "2/2 steps ok", "92/100", "summary.md"} {
		if !strings.Contains(brief, part) {
			t.Fatal(part, brief)
		}
	}
	for _, part := range []string{"## Steps", "review_run", "pack1"} {
		if !strings.Contains(full, part) {
			t.Fatal(part, full)
		}
	}
}
func TestSourceWorkflowDeliveryOriginalBriefAndReportableAssertions(t *testing.T) {
	t.Parallel()
	got := WorkflowBriefSummary(json.RawMessage(`{"reply":"Did   the\n\nthing."}`))
	if got == nil || *got != "Did the thing." {
		t.Fatal(got)
	}
	got = WorkflowBriefSummary(encodeRaw(map[string]any{"reply": strings.Repeat("First sentence. ", 80)}))
	if got == nil || len([]rune(*got)) > 701 || !strings.HasSuffix(*got, "…") {
		t.Fatal(got)
	}
	if WorkflowBriefSummary(json.RawMessage(`{"score":5}`)) != nil {
		t.Fatal("structural output summarized")
	}
	for _, kind := range []string{"agent_prompt", "loop", "git_pr", "prepare_context"} {
		if !WorkflowReportable(kind) {
			t.Fatal(kind)
		}
	}
	for _, kind := range []string{"review_run", "log", "condition", "manual_trigger"} {
		if WorkflowReportable(kind) {
			t.Fatal(kind)
		}
	}
}
func TestSourceWorkflowDeliveryOriginalChatTargetAssertions(t *testing.T) {
	t.Parallel()
	wf := Workflow{WorkspaceID: "wf-ws"}
	target := ResolveWorkflowChatTarget(wf, json.RawMessage(`{"channel":"slack","chat":"C123","thread":"169.1","origin_workspace_id":"trigger-ws"}`))
	if target == nil || target.Channel != channelmodel.Slack || target.Chat != "C123" || target.Thread == nil || *target.Thread != "169.1" || target.WorkspaceID != "wf-ws" {
		t.Fatal(target)
	}
	target = ResolveWorkflowChatTarget(wf, json.RawMessage(`{"channel":"slack","chat":"C1","result_chat":"C2","result_channel":"telegram"}`))
	if target == nil || target.Channel != channelmodel.Telegram || target.Chat != "C2" || target.WorkspaceID != "wf-ws" || target.Thread != nil {
		t.Fatal(target)
	}
	if ResolveWorkflowChatTarget(wf, json.RawMessage(`{"repo_id":"r"}`)) != nil || ResolveWorkflowChatTarget(wf, json.RawMessage(`{"channel":"webhook","chat":"x"}`)) != nil {
		t.Fatal("manual/webhook produced chat target")
	}
}
func TestWorkflowDeliverySourceEmptyStringsCaseAndSignedScore(t *testing.T) {
	t.Parallel()
	wf := Workflow{WorkspaceID: "own", Name: "Evidence"}
	for _, raw := range []string{`null`, `[]`, `{"channel":"Slack","chat":"C"}`, `{"channel":"slack","chat":""}`} {
		if ResolveWorkflowChatTarget(wf, json.RawMessage(raw)) != nil {
			t.Fatal(raw)
		}
	}
	target := ResolveWorkflowChatTarget(wf, json.RawMessage(`{"channel":"slack","chat":" ","thread":"origin","result_chat":"override","result_thread":""}`))
	if target == nil || target.Chat != "override" || target.Thread != nil {
		t.Fatal(target)
	}
	for _, raw := range []string{`{"score":1.0}`, `{"score":18446744073709551615}`, `{"score":"9"}`} {
		brief, _ := BuildWorkflowRunSummary(wf, []NodeRunState{{NodeID: "x", Status: NodeSuccess, Output: json.RawMessage(raw)}}, RunSuccess, nil)
		if strings.Contains(brief, "Review score:") {
			t.Fatal(raw, brief)
		}
	}
	brief, _ := BuildWorkflowRunSummary(wf, []NodeRunState{{NodeID: "x", Status: NodeSuccess, Output: json.RawMessage(`{"score":-3}`)}}, RunSuccess, nil)
	if !strings.Contains(brief, "-3/100") {
		t.Fatal(brief)
	}
	if got := WorkflowBriefSummary(json.RawMessage(`{"reply":" ","summary":"must not override first existing string"}`)); got != nil {
		t.Fatal(got)
	}
}
