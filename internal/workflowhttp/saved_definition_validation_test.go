package workflowhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/core"
	"otto/internal/workflows"
	"testing"
)

func TestSavedWorkflowRejectsDanglingContinuation(t *testing.T) {
	f := setup(t)
	wf := decode[workflows.Workflow](t, req(t, f, "POST", "/workspaces/"+f.ws+"/workflows", `{
		"name":"Saved continuation",
		"graph":{
			"nodes":[
				{"id":"s","kind":"manual_trigger"},
				{"id":"a","kind":"agent_prompt","params":{"prompt":"first","provider":"claude"}},
				{"id":"b","kind":"agent_prompt","params":{"prompt":"second","provider":"claude","continue_from":"a"}}
			],
			"edges":[
				{"id":"sa","source":"s","target":"a"},
				{"id":"ab","source":"a","target":"b"},
				{"id":"sb","source":"s","target":"b"}
			]
		}
	}`))
	if wf.Version != 1 {
		t.Fatalf("initial version = %d, want 1", wf.Version)
	}
	path := "/workflows/" + wf.ID
	versionPath := path + "/versions/1"
	liveBefore := req(t, f, "GET", path, "")
	versionBefore := req(t, f, "GET", versionPath, "")
	before := decode[workflows.WorkflowVersion](t, versionBefore)
	if before.WorkflowID != wf.ID || before.Version != 1 {
		t.Fatalf("unexpected initial snapshot: %+v", before)
	}

	// Deleting step a removes its edges and leaves b's configured continuation.
	const invalidGraph = `{
		"nodes":[
			{"id":"s","kind":"manual_trigger"},
			{"id":"b","kind":"agent_prompt","params":{"prompt":"second","provider":"claude","continue_from":"a"}}
		],
		"edges":[{"id":"sb","source":"s","target":"b"}]
	}`
	const issueText = "continue_from names a step that does not exist: 'a'."
	w := req(t, f, "PATCH", path, `{"expected_version":1,"graph":`+invalidGraph+`}`)
	var problem core.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &problem); w.Code != http.StatusBadRequest || err != nil ||
		problem.Code != "invalid" || problem.Message != "invalid: b: "+issueText {
		t.Fatalf("invalid save = HTTP %d %s, want exact 400 and unchanged history", w.Code, w.Body.String())
	}

	liveAfter := req(t, f, "GET", path, "")
	reopened := decode[workflows.Workflow](t, liveAfter)
	historyPath := path + "/versions?summary=true"
	history := decode[[]workflows.WorkflowVersionSummary](t, req(t, f, "GET", historyPath, ""))
	versionAfter := req(t, f, "GET", versionPath, "")
	if liveBefore.Code != http.StatusOK || liveAfter.Body.String() != liveBefore.Body.String() ||
		reopened.ID != wf.ID || reopened.Version != 1 ||
		len(history) != 1 || history[0].ID != before.ID ||
		versionAfter.Code != http.StatusOK || versionAfter.Body.String() != versionBefore.Body.String() {
		t.Fatalf("invalid save changed the live definition or v1 snapshot: live=%+v history=%+v", reopened, history)
	}

	type issue struct {
		NodeID  string `json:"node_id"`
		Field   string `json:"field"`
		Message string `json:"message"`
		Class   string `json:"class"`
	}
	report := decode[struct {
		Valid  bool    `json:"valid"`
		Issues []issue `json:"issues"`
	}](t, req(t, f, "POST", path+"/validate", `{"graph":`+invalidGraph+`}`))
	wantIssue := issue{NodeID: "b", Field: "continue_from", Message: issueText, Class: "save"}
	if report.Valid || len(report.Issues) != 1 || report.Issues[0] != wantIssue {
		t.Fatalf("editor validation = %+v, want one Save-class continuation issue", report)
	}

	// Clearing the stored reference makes the same deletion a valid save.
	edited := decode[workflows.Workflow](t, req(t, f, "PATCH", path, `{
		"expected_version":1,
		"graph":{
			"nodes":[
				{"id":"s","kind":"manual_trigger"},
				{"id":"b","kind":"agent_prompt","params":{"prompt":"second","provider":"claude"}}
			],
			"edges":[{"id":"sb","source":"s","target":"b"}]
		}
	}`))
	reopened = decode[workflows.Workflow](t, req(t, f, "GET", path, ""))
	history = decode[[]workflows.WorkflowVersionSummary](t, req(t, f, "GET", historyPath, ""))
	if edited.ID != wf.ID || edited.Version != 2 || reopened.Version != 2 ||
		len(history) != 2 || history[0].Version != 2 || history[0].Note != "edited" ||
		history[0].CreatedBy != f.owner.ID || history[1].ID != before.ID {
		t.Fatalf("repaired save did not publish exactly one version: live=%+v history=%+v", reopened, history)
	}

	// An explicit stale version wins over graph validation. Older callers
	// omitting it still get a Save refusal for the invalid definition.
	w = req(t, f, "PATCH", path, `{"expected_version":1,"graph":`+invalidGraph+`}`)
	problem = core.Problem{}
	if err := json.Unmarshal(w.Body.Bytes(), &problem); w.Code != http.StatusConflict || err != nil ||
		problem.Code != "conflict" || problem.Message != "conflict: workflow changed elsewhere (now version 2)" {
		t.Fatalf("stale invalid save = HTTP %d %s, want signed version conflict", w.Code, w.Body.String())
	}
	w = req(t, f, "PATCH", path, `{"graph":`+invalidGraph+`}`)
	problem = core.Problem{}
	if err := json.Unmarshal(w.Body.Bytes(), &problem); w.Code != http.StatusBadRequest || err != nil ||
		problem.Code != "invalid" || problem.Message != "invalid: b: "+issueText {
		t.Fatalf("omitted-version invalid save = HTTP %d %s, want signed graph refusal", w.Code, w.Body.String())
	}
	final := decode[workflows.Workflow](t, req(t, f, "GET", path, ""))
	finalHistory := decode[[]workflows.WorkflowVersionSummary](t, req(t, f, "GET", historyPath, ""))
	if final.ID != wf.ID || final.Version != 2 || len(finalHistory) != 2 ||
		finalHistory[0].ID != history[0].ID || finalHistory[1].ID != before.ID {
		t.Fatalf("refused saves changed v2 or history: live=%+v history=%+v", final, finalHistory)
	}
}
