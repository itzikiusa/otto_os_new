package automation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/workflows"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestScheduledNativeReportReopenAndWorkflowConversionOwnershipScopeNoSend(t *testing.T) {
	ctx := context.Background()
	f := scheduledHTTPSetup(t)

	wCreate := f.call(t, "owner", http.MethodPost, "/api/v1/workspaces/ws/scheduled-tasks", `{
		"name": "Compliance Digest",
		"kind": "agent_prompt",
		"prompt": "Summarize workspace checks",
		"provider": "shell",
		"schedule": {"cadence": "daily", "hour": 9, "minute": 30},
		"timezone": "UTC",
		"destination": {"type": "none"},
		"enabled": true
	}`)
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", wCreate.Code, wCreate.Body.String())
	}
	var task ScheduledTask
	must(t, json.Unmarshal(wCreate.Body.Bytes(), &task))
	if task.CreatedBy == nil || *task.CreatedBy != f.users["owner"].ID || task.WorkspaceID != "ws" {
		t.Fatalf("unexpected task ownership/scope: %+v", task)
	}

	run, e := f.o.Tasks.CreateRun(ctx, NewRun{TaskID: task.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	reportBody := "# Compliance Digest\n\nAll checks passed with zero external sends.\n"
	rel := filepath.Join(task.ID, run.ID+".md")
	abs := filepath.Join(f.o.DataDir, "scheduled", rel)
	must(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	must(t, os.WriteFile(abs, []byte(reportBody), 0o600))
	hash := ReportHash(reportBody)
	must(t, f.o.Tasks.FinishRun(ctx, run.ID, FinishRun{
		Status: "ok", Summary: "All checks passed", ReportPath: &abs, ReportRel: &rel,
		ReportHash: &hash, Delivered: false, Attempts: 1,
	}))

	// Discover the ACTUAL persisted SQLite path via PRAGMA database_list and reopen it in a fresh state.Store!
	var seq int
	var dbName, dbPath string
	must(t, f.o.Tasks.store.Reader.QueryRowContext(ctx, `PRAGMA database_list`).Scan(&seq, &dbName, &dbPath))
	if dbPath == "" {
		t.Fatalf("expected file-backed SQLite DB path from PRAGMA database_list")
	}
	reopenedDB, e := state.Open(ctx, dbPath)
	must(t, e)
	defer reopenedDB.Close()

	reopenedOpts := f.o
	reopenedOpts.Tasks = NewScheduledTasksRepo(reopenedDB)
	reopenedSvc := &ScheduledService{ctx: ctx, o: reopenedOpts}
	reopenedH, e := NewScheduledHTTP(ScheduledHTTPOptions{
		Service: reopenedSvc,
		Resolve: func(r *http.Request) (auth.Context, error) {
			return auth.New(reopenedDB).Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		},
		Policy: NewScheduledHTTPPolicy(reopenedDB, func(*http.Request, auth.Context, string) error { return nil }),
	})
	must(t, e)
	callReopened := func(who, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.tokens[who])
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		reopenedH.ServeHTTP(w, r)
		return w
	}

	reportPath := "/api/v1/scheduled-tasks/runs/" + run.ID + "/report"
	wGet := callReopened("viewer", http.MethodGet, reportPath, "")
	if wGet.Code != http.StatusOK || wGet.Body.String() != reportBody {
		t.Fatalf("reopened report GET mismatch: code=%d body=%q", wGet.Code, wGet.Body.String())
	}
	if ct := wGet.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("unexpected report Content-Type: %q", ct)
	}
	wHead := callReopened("viewer", http.MethodHead, reportPath, "")
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get("Content-Length") != strconv.Itoa(len(reportBody)) {
		t.Fatalf("reopened report HEAD mismatch: code=%d len=%d cl=%q", wHead.Code, wHead.Body.Len(), wHead.Header().Get("Content-Length"))
	}
	if wOut := callReopened("outsider", http.MethodGet, reportPath, ""); wOut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-workspace outsider on report, got %d", wOut.Code)
	}

	convertPath := "/api/v1/scheduled-tasks/" + task.ID + "/convert-to-workflow"
	if w := callReopened("viewer", http.MethodPost, convertPath, `{"disable_task":false}`); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer convert, got %d", w.Code)
	}
	if w := callReopened("bob", http.MethodPost, convertPath, `{"disable_task":true}`); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner disable_task=true convert, got %d", w.Code)
	}

	wConv := callReopened("owner", http.MethodPost, convertPath, `{"disable_task":true}`)
	if wConv.Code != http.StatusOK {
		t.Fatalf("owner convert failed: %d %s", wConv.Code, wConv.Body.String())
	}
	var convResp struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}
	must(t, json.Unmarshal(wConv.Body.Bytes(), &convResp))
	if convResp.WorkflowID == "" || convResp.TriggerID == nil || *convResp.TriggerID == "" {
		t.Fatalf("missing workflow_id/trigger_id: %+v", convResp)
	}

	wfStore := workflows.NewStore(reopenedDB)
	wf, e := wfStore.Get(ctx, convResp.WorkflowID)
	must(t, e)
	if wf.WorkspaceID != "ws" || wf.CreatedBy != f.users["owner"].ID {
		t.Fatalf("converted workflow lost workspace scope or ownership: ws=%q created_by=%q", wf.WorkspaceID, wf.CreatedBy)
	}
	for _, node := range wf.Graph.Nodes {
		if node.Kind == "channel_notify" {
			t.Fatalf("destination=none conversion must NOT emit channel_notify node: %+v", wf.Graph.Nodes)
		}
	}
	afterTask, e := reopenedOpts.Tasks.Get(ctx, task.ID)
	must(t, e)
	if afterTask.Enabled {
		t.Fatalf("disable_task=true conversion must disable source task")
	}

	_, e = reopenedDB.Writer.ExecContext(ctx, `UPDATE workspaces SET archived=1 WHERE id='ws'`)
	must(t, e)
	if wArch := callReopened("owner", http.MethodPost, convertPath, `{"disable_task":false}`); wArch.Code != http.StatusConflict {
		t.Fatalf("expected 409 on convert in archived workspace, got %d %s", wArch.Code, wArch.Body.String())
	}
}
