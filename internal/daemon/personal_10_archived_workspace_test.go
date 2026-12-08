package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/automation"
	"otto/internal/personalagentsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"testing"
	"time"
)

// TestIntegratedArchivedWorkspaceHidesRoutinesAndPreventsDispatch verifies that
// archiving a workspace hides its saved Personal Agents and Scheduled Tasks from
// ordinary workspace lists and prevents both schedulers from dispatching due
// occurrences, while unarchiving restores visibility with zero data loss.
func TestIntegratedArchivedWorkspaceHidesRoutinesAndPreventsDispatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		baseLookup := o.ProviderHost.LookupEnv
		o.ProviderHost.LookupEnv = func(key string) (string, bool) {
			if key == "OTTO_E2E" {
				return "1", true
			}
			return baseLookup(key)
		}
	})
	handler := f.app.handler
	owner, token := seedAccount(t, f, "p10-owner", true)
	wsDir := t.TempDir()
	ws, err := workspaces.New(f.store).Create(ctx, "P10 Archive WS", wsDir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}

	paListPath := "/api/v1/workspaces/" + ws.ID + "/personal-agents"
	stListPath := "/api/v1/workspaces/" + ws.ID + "/scheduled-tasks"

	w := call(t, handler, "POST", paListPath, `{"name":"P10 Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, token, nil)
	status(t, w, 200)
	var agent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	w = call(t, handler, "POST", "/api/v1/personal-agents/"+agent.ID+"/schedules", `{"schedule":{"cadence":"interval","every_min":60},"timezone":"UTC","directive":"P10 routine","enabled":true,"permission":"directed"}`, token, nil)
	status(t, w, 200)
	var sched personalagentsrepo.PersonalAgentSchedule
	if err := json.Unmarshal(w.Body.Bytes(), &sched); err != nil {
		t.Fatal(err)
	}
	cwdRaw, _ := json.Marshal(wsDir)
	w = call(t, handler, "POST", stListPath, `{"name":"P10 Task","provider":"shell","cwd":`+string(cwdRaw)+`,"prompt":"printf '# P10\\n'","sandbox":"none","timezone":"UTC","schedule":{"cadence":"interval","every_min":60},"destination":{"type":"none"},"enabled":true}`, token, nil)
	status(t, w, 200)
	var task automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}

	// Visible before archive.
	w = call(t, handler, "GET", paListPath, "", token, nil)
	status(t, w, 200)
	var paBefore []personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &paBefore); err != nil || len(paBefore) != 1 {
		t.Fatalf("expected 1 PA before archive, got %v (%+v)", err, paBefore)
	}
	w = call(t, handler, "GET", stListPath, "", token, nil)
	status(t, w, 200)
	var stBefore []automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &stBefore); err != nil || len(stBefore) != 1 {
		t.Fatalf("expected 1 ST before archive, got %v (%+v)", err, stBefore)
	}

	// Archive workspace -> both lists hide saved items & due ticks do NOT dispatch.
	status(t, call(t, handler, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"archived":true}`, token, nil), 200)
	w = call(t, handler, "GET", paListPath, "", token, nil)
	status(t, w, 200)
	var paArchived []personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &paArchived); err != nil || len(paArchived) != 0 {
		t.Fatalf("archived workspace leaked personal agents: %v (%+v)", err, paArchived)
	}
	w = call(t, handler, "GET", stListPath, "", token, nil)
	status(t, w, 200)
	var stArchived []automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &stArchived); err != nil || len(stArchived) != 0 {
		t.Fatalf("archived workspace leaked scheduled tasks: %v (%+v)", err, stArchived)
	}

	past := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	if _, err := f.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET armed_at=?, last_run_at=?, next_run_at=? WHERE id=?`, past, past, past, sched.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `UPDATE scheduled_tasks SET armed_at=?, last_run_at=?, next_run_at=? WHERE id=?`, past, past, past, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.personalAssistant.engine.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.app.automation.scheduled.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)

	paRuns, err := personalagentsrepo.New(f.store).ListRuns(ctx, agent.ID, 10)
	if err != nil || len(paRuns) != 0 {
		t.Fatalf("archived workspace dispatched PA run: %v (%+v)", err, paRuns)
	}
	stRuns, err := automation.NewScheduledTasksRepo(f.store).ListRuns(ctx, task.ID, 10)
	if err != nil || len(stRuns) != 0 {
		t.Fatalf("archived workspace dispatched ST run: %v (%+v)", err, stRuns)
	}

	// Unarchive restores saved PA & ST cleanly.
	status(t, call(t, handler, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"archived":false}`, token, nil), 200)
	w = call(t, handler, "GET", paListPath, "", token, nil)
	status(t, w, 200)
	var paRestored []personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &paRestored); err != nil || len(paRestored) != 1 || paRestored[0].ID != agent.ID {
		t.Fatalf("unarchived workspace did not restore PA: %v (%+v)", err, paRestored)
	}
	w = call(t, handler, "GET", stListPath, "", token, nil)
	status(t, w, 200)
	var stRestored []automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &stRestored); err != nil || len(stRestored) != 1 || stRestored[0].ID != task.ID {
		t.Fatalf("unarchived workspace did not restore ST: %v (%+v)", err, stRestored)
	}
}
