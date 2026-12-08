package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/core"
	"testing"
)

func TestScheduledPauseResumeManualRunAndArchivedWorkspaceGate(t *testing.T) {
	ctx := context.Background()
	f := scheduledHTTPSetup(t)

	wCreate := f.call(t, "owner", http.MethodPost, "/api/v1/workspaces/ws/scheduled-tasks", `{
		"name": "Nightly Audit",
		"kind": "agent_prompt",
		"prompt": "echo ok",
		"provider": "shell",
		"schedule": {"cadence": "daily", "hour": 6, "minute": 0},
		"timezone": "UTC",
		"destination": {"type": "none"},
		"enabled": true
	}`)
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", wCreate.Code, wCreate.Body.String())
	}
	var createdResp struct{ ID string `json:"id"` }
	must(t, json.Unmarshal(wCreate.Body.Bytes(), &createdResp))
	created, e := f.o.Tasks.Get(ctx, createdResp.ID)
	must(t, e)
	if !created.Enabled || created.NextRunAt == nil {
		t.Fatalf("expected enabled task with next_run_at: %+v", created)
	}
	taskPath := "/api/v1/scheduled-tasks/" + created.ID

	// 2) Pause via PATCH {enabled:false}: read DB row via repo.Get because generations are json:"-".
	wPause := f.call(t, "owner", http.MethodPatch, taskPath, `{"enabled":false}`)
	if wPause.Code != http.StatusOK {
		t.Fatalf("pause failed: %d %s", wPause.Code, wPause.Body.String())
	}
	paused, e := f.o.Tasks.Get(ctx, created.ID)
	must(t, e)
	if paused.Enabled || paused.AdmissionGeneration != created.AdmissionGeneration+1 || paused.ScheduleGeneration != created.ScheduleGeneration {
		t.Fatalf("pause transition mismatch: before=%+v after=%+v", created, paused)
	}
	enabledList, e := f.o.Tasks.ListEnabled(ctx)
	must(t, e)
	for _, row := range enabledList {
		if row.ID == created.ID {
			t.Fatalf("paused task must not appear in ListEnabled")
		}
	}

	// 3) While paused: scheduled admission MUST fail with Conflict, while manual admission MUST succeed.
	if _, e := f.o.Tasks.AdmitRun(ctx, paused, "schedule"); e == nil {
		t.Fatalf("expected scheduled AdmitRun on paused task to fail")
	} else {
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Conflict {
			t.Fatalf("expected Conflict for scheduled AdmitRun on paused task, got %v", e)
		}
	}
	manualRun, e := f.o.Tasks.AdmitRun(ctx, paused, "manual")
	must(t, e)
	if manualRun.Trigger != "manual" || manualRun.Status != "running" {
		t.Fatalf("manual AdmitRun on paused task failed: %+v", manualRun)
	}
	must(t, f.o.Tasks.FinishRun(ctx, manualRun.ID, FinishRun{Status: "ok", Summary: "manual ok", Attempts: 1}))

	// 4) Resume via PATCH {enabled:true}: rearms armed_at, bumps schedule_generation, restores ListEnabled.
	wResume := f.call(t, "owner", http.MethodPatch, taskPath, `{"enabled":true}`)
	if wResume.Code != http.StatusOK {
		t.Fatalf("resume failed: %d %s", wResume.Code, wResume.Body.String())
	}
	resumed, e := f.o.Tasks.Get(ctx, created.ID)
	must(t, e)
	if !resumed.Enabled || resumed.AdmissionGeneration != paused.AdmissionGeneration+2 || resumed.ScheduleGeneration != paused.ScheduleGeneration || resumed.NextRunAt == nil {
		t.Fatalf("resume transition mismatch: paused=%+v resumed=%+v", paused, resumed)
	}

	// 5) Archive workspace: list returns [], ListEnabled returns [], create/manual-run/resume/AdmitRun ALL refuse with 409 Conflict.
	_, e = f.o.Tasks.store.Writer.ExecContext(ctx, `UPDATE workspaces SET archived=1 WHERE id='ws'`)
	must(t, e)

	wList := f.call(t, "viewer", http.MethodGet, "/api/v1/workspaces/ws/scheduled-tasks", "")
	if wList.Code != http.StatusOK || wList.Body.String() != "[]" {
		t.Fatalf("archived workspace list expected 200 [], got %d %q", wList.Code, wList.Body.String())
	}
	enabledAfterArchive, e := f.o.Tasks.ListEnabled(ctx)
	must(t, e)
	if len(enabledAfterArchive) != 0 {
		t.Fatalf("archived workspace tasks must not appear in ListEnabled: %+v", enabledAfterArchive)
	}
	wCreateArch := f.call(t, "owner", http.MethodPost, "/api/v1/workspaces/ws/scheduled-tasks", `{"name":"Blocked","prompt":"hi","provider":"shell","schedule":{"cadence":"hourly"}}`)
	if wCreateArch.Code != http.StatusConflict {
		t.Fatalf("expected 409 on create in archived workspace, got %d %s", wCreateArch.Code, wCreateArch.Body.String())
	}
	wRunArch := f.call(t, "owner", http.MethodPost, taskPath+"/run", "")
	if wRunArch.Code != http.StatusConflict {
		t.Fatalf("expected 409 on manual run in archived workspace, got %d %s", wRunArch.Code, wRunArch.Body.String())
	}
	wResumeArch := f.call(t, "owner", http.MethodPatch, taskPath, `{"enabled":true}`)
	if wResumeArch.Code != http.StatusConflict {
		t.Fatalf("expected 409 on resume in archived workspace, got %d %s", wResumeArch.Code, wResumeArch.Body.String())
	}
	for _, trig := range []string{"manual", "schedule"} {
		_, e := f.o.Tasks.AdmitRun(ctx, resumed, trig)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Conflict {
			t.Fatalf("expected Conflict from AdmitRun(%s) in archived workspace, got %v", trig, e)
		}
	}
	runs, e := f.o.Tasks.ListRuns(ctx, created.ID, 10)
	must(t, e)
	if len(runs) != 1 || runs[0].ID != manualRun.ID {
		t.Fatalf("archived workspace gate admitted unexpected runs: %+v", runs)
	}
}
