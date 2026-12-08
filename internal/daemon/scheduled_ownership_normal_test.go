package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/automation"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"testing"
)

// TestIntegratedScheduledTaskOwnershipNormalProof verifies normal scheduled-task
// ownership boundaries through the real mounted f.app.handler, existing SQLite
// persistence, and workspace/feature RBAC (zero real delivery or execution):
//   - created_by stamped on POST /api/v1/workspaces/{id}/scheduled-tasks;
//   - PATCH /api/v1/scheduled-tasks/{id} blocks non-owner Editor changes to
//     owner-only fields (prompt, destination) while allowing open schedule/toggle
//     edits and owner/admin writes;
//   - POST /api/v1/scheduled-tasks/{id}/convert-to-workflow requires task owner
//     or workspace Admin when disable_task=true (zero leaked workflows on 403)
//     and attributes workflow_triggers.updated_by to the converting actor.
func TestIntegratedScheduledTaskOwnershipNormalProof(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := integrated(t, nil)
	handler := f.app.handler

	owner, ownerToken := seedAccount(t, f, "sched-own-owner", false)
	otherEditor, editorToken := seedAccount(t, f, "sched-own-editor", false)
	wsAdmin, adminToken := seedAccount(t, f, "sched-own-admin", false)
	viewer, viewerToken := seedAccount(t, f, "sched-own-viewer", false)

	ws, err := workspaces.New(f.store).Create(ctx, "Scheduled Ownership WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	wsRepo := workspaces.New(f.store)
	for _, m := range []struct {
		uid  string
		role workspaces.Role
	}{
		{owner.ID, workspaces.Editor},
		{otherEditor.ID, workspaces.Editor},
		{wsAdmin.ID, workspaces.Admin},
		{viewer.ID, workspaces.Viewer},
	} {
		if err := wsRepo.SetMember(ctx, ws.ID, m.uid, m.role); err != nil {
			t.Fatal(err)
		}
	}
	grants := access.NewGrantsRepo(f.store)
	for _, g := range []struct {
		uid string
		cap access.Capability
	}{
		{owner.ID, access.Edit},
		{otherEditor.ID, access.Edit},
		{wsAdmin.ID, access.Edit},
		{viewer.ID, access.View},
	} {
		if err := grants.SetGrants(ctx, g.uid, []access.Grant{{Feature: access.ScheduledTasks, Capability: g.cap}}); err != nil {
			t.Fatal(err)
		}
	}

	base := "/api/v1/workspaces/" + ws.ID + "/scheduled-tasks"
	createTask := func(name string) automation.ScheduledTask {
		t.Helper()
		body := `{"name":"` + name + `","provider":"shell","prompt":"printf 'ok\\n'","enabled":true,"schedule":{"cadence":"interval","every_min":60},"timezone":"UTC","destination":{"type":"none"}}`
		w := call(t, handler, "POST", base, body, ownerToken, nil)
		status(t, w, 200)
		var task automation.ScheduledTask
		if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.ID == "" {
			t.Fatalf("create task %s: %v (%s)", name, err, w.Body.String())
		}
		if task.CreatedBy == nil || *task.CreatedBy != owner.ID {
			t.Fatalf("expected created_by=%q, got %+v", owner.ID, task.CreatedBy)
		}
		return task
	}

	assertTriggerActor := func(triggerID, wantActor string) {
		t.Helper()
		var updatedBy, updatedByAt sql.NullString
		err := f.store.Reader.QueryRowContext(ctx, `SELECT updated_by, updated_by_at FROM workflow_triggers WHERE id = ?`, triggerID).Scan(&updatedBy, &updatedByAt)
		if err != nil {
			t.Fatalf("read trigger %s ownership: %v", triggerID, err)
		}
		if !updatedBy.Valid || updatedBy.String != wantActor || !updatedByAt.Valid || updatedByAt.String == "" {
			t.Fatalf("trigger %s ownership mismatch: updated_by=%+v updated_by_at=%+v want=%q", triggerID, updatedBy, updatedByAt, wantActor)
		}
	}

	// 1. PATCH ownership boundary (owner-only fields vs open schedule/enabled fields).
	task1 := createTask("Owner Protected Task 1")
	task1Path := "/api/v1/scheduled-tasks/" + task1.ID
	status(t, call(t, handler, "PATCH", task1Path, `{"prompt":"hijacked prompt"}`, editorToken, nil), 403)
	status(t, call(t, handler, "PATCH", task1Path, `{"destination":{"type":"webhook","url":"https://example.invalid"}}`, editorToken, nil), 403)
	status(t, call(t, handler, "PATCH", task1Path, `{"enabled":false}`, viewerToken, nil), 403)
	status(t, call(t, handler, "PATCH", task1Path, `{"enabled":false}`, editorToken, nil), 200)
	status(t, call(t, handler, "PATCH", task1Path, `{"enabled":true}`, editorToken, nil), 200)
	status(t, call(t, handler, "PATCH", task1Path, `{"prompt":"printf 'owner-ok\\n'"}`, ownerToken, nil), 200)
	status(t, call(t, handler, "PATCH", task1Path, `{"prompt":"printf 'admin-ok\\n'"}`, adminToken, nil), 200)

	// 2. Convert-to-workflow ownership: non-owner Editor refused on disable_task=true (zero leaked workflows).
	convert1 := task1Path + "/convert-to-workflow"
	status(t, call(t, handler, "POST", convert1, `{"disable_task":true}`, viewerToken, nil), 403)
	status(t, call(t, handler, "POST", convert1, `{"disable_task":true}`, editorToken, nil), 403)
	wfStore := workflows.NewStore(f.store)
	wfs, err := wfStore.List(ctx, ws.ID)
	if err != nil || len(wfs) != 0 {
		t.Fatalf("403 convert-to-workflow leaked workflows: %v (%d)", err, len(wfs))
	}
	stillEnabled, err := automation.NewScheduledTasksRepo(f.store).Get(ctx, task1.ID)
	if err != nil || !stillEnabled.Enabled {
		t.Fatalf("403 convert-to-workflow mutated task enabled: %v (%+v)", err, stillEnabled)
	}

	// Non-owner Editor MAY convert without disabling the owner's task; trigger updated_by records editor.
	w := call(t, handler, "POST", convert1, `{"disable_task":false}`, editorToken, nil)
	status(t, w, 200)
	var convEditor struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &convEditor); err != nil || convEditor.WorkflowID == "" || convEditor.TriggerID == nil {
		t.Fatalf("editor non-disable convert: %v (%s)", err, w.Body.String())
	}
	wfEditor, err := wfStore.Get(ctx, convEditor.WorkflowID)
	if err != nil || wfEditor.CreatedBy != otherEditor.ID {
		t.Fatalf("expected editor workflow created_by=%q, got %v (%+v)", otherEditor.ID, err, wfEditor)
	}
	assertTriggerActor(*convEditor.TriggerID, otherEditor.ID)
	stillEnabled, err = automation.NewScheduledTasksRepo(f.store).Get(ctx, task1.ID)
	if err != nil || !stillEnabled.Enabled {
		t.Fatalf("disable_task=false disabled original task: %v (%+v)", err, stillEnabled)
	}

	// Owner MAY convert with disable_task=true; original task disabled & trigger updated_by records owner.
	w = call(t, handler, "POST", convert1, `{"disable_task":true}`, ownerToken, nil)
	status(t, w, 200)
	var convOwner struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &convOwner); err != nil || convOwner.WorkflowID == "" || convOwner.TriggerID == nil {
		t.Fatalf("owner disable convert: %v (%s)", err, w.Body.String())
	}
	assertTriggerActor(*convOwner.TriggerID, owner.ID)
	disabledByOwner, err := automation.NewScheduledTasksRepo(f.store).Get(ctx, task1.ID)
	if err != nil || disabledByOwner.Enabled {
		t.Fatalf("owner disable_task=true did not disable task: %v (%+v)", err, disabledByOwner)
	}

	// Workspace Admin MAY convert another owner's task with disable_task=true; trigger updated_by records admin.
	task2 := createTask("Owner Protected Task 2")
	w = call(t, handler, "POST", "/api/v1/scheduled-tasks/"+task2.ID+"/convert-to-workflow", `{"disable_task":true}`, adminToken, nil)
	status(t, w, 200)
	var convAdmin struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &convAdmin); err != nil || convAdmin.WorkflowID == "" || convAdmin.TriggerID == nil {
		t.Fatalf("admin disable convert: %v (%s)", err, w.Body.String())
	}
	wfAdmin, err := wfStore.Get(ctx, convAdmin.WorkflowID)
	if err != nil || wfAdmin.CreatedBy != wsAdmin.ID {
		t.Fatalf("expected admin workflow created_by=%q, got %v (%+v)", wsAdmin.ID, err, wfAdmin)
	}
	assertTriggerActor(*convAdmin.TriggerID, wsAdmin.ID)
	disabledByAdmin, err := automation.NewScheduledTasksRepo(f.store).Get(ctx, task2.ID)
	if err != nil || disabledByAdmin.Enabled {
		t.Fatalf("admin disable_task=true did not disable task: %v (%+v)", err, disabledByAdmin)
	}
}
