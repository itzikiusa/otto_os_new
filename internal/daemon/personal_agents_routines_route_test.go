package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/automation"
	"otto/internal/personalagentsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

// TestIntegratedPersonalAgentsAndScheduledTasksOrdinaryPageProof verifies the
// mounted Personal Agents + Scheduled Tasks ordinary page flows through real
// f.app.handler, existing SQLite persistence, and owner/RBAC authority:
//   - saved Personal Agents list, schedule CRUD, owner-only directive guard,
//     and manual run mount (zero external provider/delivery);
//   - saved Scheduled Tasks list and local shell manual run + report mount
//     (destination: none, zero real delivery);
//   - GET/HEAD /api/v1/personal-agents/{id}/routines (exact UI routines shape,
//     labels, paused/active next_runs, auth/RBAC floors, and optional adopted
//     0203+ delivery_json support without migrations).
func TestIntegratedPersonalAgentsAndScheduledTasksOrdinaryPageProof(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Opt into the built-in offline E2E orchestrator so manual PA runs settle
	// deterministically without spawning live providers or sleeping in retry backoff.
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

	owner, ownerToken := seedAccount(t, f, "pa-ordinary-owner", false)
	otherEditor, editorToken := seedAccount(t, f, "pa-ordinary-editor", false)
	viewer, viewerToken := seedAccount(t, f, "pa-ordinary-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "pa-ordinary-outsider", false)

	wsDir := t.TempDir()
	ws, err := workspaces.New(f.store).Create(ctx, "PA Ordinary Page WS", wsDir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	wsOther, err := workspaces.New(f.store).Create(ctx, "PA Other WS", t.TempDir(), outsider.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = wsOther
	wsRepo := workspaces.New(f.store)
	for _, m := range []struct {
		uid  string
		role workspaces.Role
	}{
		{owner.ID, workspaces.Editor},
		{otherEditor.ID, workspaces.Editor},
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
		{viewer.ID, access.View},
		{outsider.ID, access.Edit},
	} {
		if err := grants.SetGrants(ctx, g.uid, []access.Grant{{Feature: access.ScheduledTasks, Capability: g.cap}}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Saved Personal Agent + schedule list + owner-only guard.
	paListPath := "/api/v1/workspaces/" + ws.ID + "/personal-agents"
	status(t, call(t, handler, "GET", paListPath, "", "", nil), 401)
	w := call(t, handler, "POST", paListPath, `{"name":"Morning Brief Agent","provider":"codex","browser":false,"delivery":{"type":"none"},"enabled":true}`, ownerToken, nil)
	status(t, w, 200)
	var agent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil || agent.ID == "" {
		t.Fatalf("create personal agent: %v (%s)", err, w.Body.String())
	}
	if agent.CreatedBy == nil || *agent.CreatedBy != owner.ID {
		t.Fatalf("expected created_by=%q, got %+v", owner.ID, agent.CreatedBy)
	}
	w = call(t, handler, "GET", paListPath, "", viewerToken, nil)
	status(t, w, 200)
	var agents []personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agents); err != nil {
		t.Fatal(err)
	}
	foundAgent := false
	for _, a := range agents {
		if a.ID == agent.ID {
			foundAgent = true
		}
	}
	if !foundAgent {
		t.Fatalf("saved personal agent %s missing from list", agent.ID)
	}

	schedListPath := "/api/v1/personal-agents/" + agent.ID + "/schedules"
	w = call(t, handler, "POST", schedListPath, `{"schedule":{"cadence":"cron","expr":"0 9 * * 1-5"},"timezone":"UTC","directive":"## Morning PR brief\nSummarize open PRs cleanly.","enabled":true,"permission":"read_only"}`, ownerToken, nil)
	status(t, w, 200)
	var activeSched personalagentsrepo.PersonalAgentSchedule
	if err := json.Unmarshal(w.Body.Bytes(), &activeSched); err != nil || activeSched.ID == "" {
		t.Fatalf("create active schedule: %v (%s)", err, w.Body.String())
	}
	w = call(t, handler, "POST", schedListPath, `{"schedule":{"cadence":"interval","every_min":60},"timezone":"UTC","directive":"Long paused routine heading that should wrap neatly at a word boundary before forty-eight runes\n[Deliver: post the result to Slack as the user in #general]","enabled":false,"permission":"directed"}`, ownerToken, nil)
	status(t, w, 200)
	var pausedSched personalagentsrepo.PersonalAgentSchedule
	if err := json.Unmarshal(w.Body.Bytes(), &pausedSched); err != nil || pausedSched.ID == "" {
		t.Fatalf("create paused schedule: %v (%s)", err, w.Body.String())
	}

	// Existing owner authority: non-owner editor cannot alter directive, owner can.
	status(t, call(t, handler, "PATCH", "/api/v1/personal-agents/schedules/"+activeSched.ID, `{"directive":"Unauthorized rewrite"}`, editorToken, nil), 403)
	status(t, call(t, handler, "GET", schedListPath, "", viewerToken, nil), 200)

	// 2. New ordinary route: GET/HEAD /api/v1/personal-agents/{id}/routines.
	routinesPath := "/api/v1/personal-agents/" + agent.ID + "/routines"
	status(t, call(t, handler, "GET", routinesPath, "", "", nil), 401)
	wHeadAnon := call(t, handler, "HEAD", routinesPath, "", "", nil)
	status(t, wHeadAnon, 401)
	if wHeadAnon.Body.Len() != 0 {
		t.Fatalf("HEAD 401 returned body: %q", wHeadAnon.Body.String())
	}
	status(t, call(t, handler, "GET", routinesPath, "", outsiderToken, nil), 403)
	status(t, call(t, handler, "GET", "/api/v1/personal-agents/nonexistent-agent/routines", "", ownerToken, nil), 404)
	status(t, call(t, handler, "POST", routinesPath, `{}`, ownerToken, nil), 405)
	status(t, call(t, handler, "HEAD", routinesPath, "", viewerToken, nil), 403)
	wHeadOwner := call(t, handler, "HEAD", routinesPath, "", ownerToken, nil)
	status(t, wHeadOwner, 200)
	if wHeadOwner.Body.Len() != 0 || wHeadOwner.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD 200 contract mismatch: len=%d header=%v", wHeadOwner.Body.Len(), wHeadOwner.Header())
	}

	type routineDTO struct {
		ID          string         `json:"id"`
		AgentID     string         `json:"agent_id"`
		AgentName   string         `json:"agent_name"`
		Name        string         `json:"name"`
		Instruction string         `json:"instruction"`
		Timezone    string         `json:"timezone"`
		Enabled     bool           `json:"enabled"`
		Paused      bool           `json:"paused"`
		AgentPaused bool           `json:"agent_paused"`
		Permission  string         `json:"permission"`
		Deliver     map[string]any `json:"deliver"`
		LastRunAt   *string        `json:"last_run_at"`
		NextRuns    []string       `json:"next_runs"`
	}
	type routinesResp struct {
		Agent struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"agent"`
		UserTimezone string       `json:"user_timezone"`
		Routines     []routineDTO `json:"routines"`
	}

	w = call(t, handler, "GET", routinesPath, "", viewerToken, nil)
	status(t, w, 200)
	var got routinesResp
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode routines: %v (%s)", err, w.Body.String())
	}
	if got.Agent.ID != agent.ID || got.Agent.Name != "Morning Brief Agent" || !got.Agent.Enabled {
		t.Fatalf("unexpected agent summary: %+v", got.Agent)
	}
	if got.UserTimezone == "" || len(got.Routines) != 2 {
		t.Fatalf("unexpected routines envelope: tz=%q count=%d", got.UserTimezone, len(got.Routines))
	}
	r0, r1 := got.Routines[0], got.Routines[1]
	if r0.ID != activeSched.ID || r0.Name != "Morning PR brief" || !r0.Enabled || r0.Paused || r0.AgentPaused || r0.Permission != "read_only" {
		t.Fatalf("unexpected active routine: %+v", r0)
	}
	if r0.Deliver["type"] != "chat" || len(r0.NextRuns) != 3 {
		t.Fatalf("expected chat delivery and 3 upcoming runs, got deliver=%v next_runs=%v", r0.Deliver, r0.NextRuns)
	}
	for i, ts := range r0.NextRuns {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Fatalf("next_runs[%d]=%q invalid RFC3339: %v", i, ts, err)
		}
	}
	if r1.ID != pausedSched.ID || r1.Enabled || !r1.Paused || r1.AgentPaused || len(r1.NextRuns) != 0 {
		t.Fatalf("unexpected paused routine: %+v", r1)
	}
	if !strings.HasSuffix(r1.Name, "…") || len([]rune(r1.Name)) > 49 {
		t.Fatalf("expected truncated ellipsis routine name, got %q", r1.Name)
	}
	if r1.Deliver["type"] != "slack" || r1.Deliver["as"] != "me" {
		t.Fatalf("expected slack-as-me marker delivery, got %v", r1.Deliver)
	}

	// Verify optional adopted 0203+ delivery_json column support on the same route (zero real sends).
	if _, err := f.store.Writer.ExecContext(ctx, `ALTER TABLE personal_agent_schedules ADD COLUMN delivery_json TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET delivery_json = ? WHERE id = ?`, `{"type":"slack","chat_id":"C-synth-never-sent"}`, activeSched.ID); err != nil {
		t.Fatal(err)
	}
	w = call(t, handler, "GET", routinesPath, "", ownerToken, nil)
	status(t, w, 200)
	var adopted routinesResp
	if err := json.Unmarshal(w.Body.Bytes(), &adopted); err != nil {
		t.Fatal(err)
	}
	if adopted.Routines[0].Deliver["type"] != "slack" || adopted.Routines[0].Deliver["channel"] != "C-synth-never-sent" || adopted.Routines[0].Deliver["as"] != "bot" {
		t.Fatalf("expected adopted delivery_json slack bot mapping, got %v", adopted.Routines[0].Deliver)
	}

	// 3. Saved Personal Agent manual run mount (RBAC + run creation + cursor untouched).
	paRunPath := "/api/v1/personal-agents/" + agent.ID + "/run"
	status(t, call(t, handler, "POST", paRunPath, `{"schedule_id":"`+activeSched.ID+`"}`, viewerToken, nil), 403)
	w = call(t, handler, "POST", paRunPath, `{"schedule_id":"`+activeSched.ID+`"}`, ownerToken, nil)
	status(t, w, 200)
	var paRun personalagentsrepo.PersonalAgentRun
	if err := json.Unmarshal(w.Body.Bytes(), &paRun); err != nil || paRun.ID == "" {
		t.Fatalf("manual PA run: %v (%s)", err, w.Body.String())
	}
	if paRun.Trigger != "manual" || paRun.ScheduleID == nil || *paRun.ScheduleID != activeSched.ID {
		t.Fatalf("unexpected manual PA run row: %+v", paRun)
	}
	// Wait for the deterministic offline manual PA run to settle cleanly.
	paDeadline := time.Now().Add(5 * time.Second)
	for {
		w = call(t, handler, "GET", "/api/v1/personal-agents/"+agent.ID+"/runs", "", viewerToken, nil)
		status(t, w, 200)
		var runs []personalagentsrepo.PersonalAgentRun
		if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
			t.Fatal(err)
		}
		if len(runs) > 0 && runs[0].ID == paRun.ID && runs[0].Status == "ok" {
			if runs[0].Delivered || runs[0].Attempts != 1 {
				t.Fatalf("unexpected settled manual PA run: %+v", runs[0])
			}
			break
		}
		if len(runs) > 0 && runs[0].ID == paRun.ID && runs[0].Status != "running" {
			t.Fatalf("manual PA run settled non-ok: %+v", runs[0])
		}
		if time.Now().After(paDeadline) {
			t.Fatalf("manual PA run did not settle: %+v", runs)
		}
		time.Sleep(25 * time.Millisecond)
	}
	w = call(t, handler, "GET", "/api/v1/personal-agents/runs/"+paRun.ID+"/report", "", viewerToken, nil)
	status(t, w, 200)
	if strings.TrimSpace(w.Body.String()) == "" {
		t.Fatal("manual PA run report body empty")
	}
	// Confirm manual run never moves the schedule's last_run_at cursor.
	w = call(t, handler, "GET", routinesPath, "", ownerToken, nil)
	status(t, w, 200)
	var afterManual routinesResp
	if err := json.Unmarshal(w.Body.Bytes(), &afterManual); err != nil {
		t.Fatal(err)
	}
	if afterManual.Routines[0].LastRunAt != nil {
		t.Fatalf("manual run mutated schedule last_run_at: %+v", afterManual.Routines[0].LastRunAt)
	}

	// 4. Saved Scheduled Task list + manual local shell run + report mount (zero real delivery).
	stListPath := "/api/v1/workspaces/" + ws.ID + "/scheduled-tasks"
	status(t, call(t, handler, "GET", stListPath, "", "", nil), 401)
	w = call(t, handler, "POST", stListPath, `{"name":"Synthetic Shell Check","provider":"shell","prompt":"printf '# Synthetic Task OK\\n'","cwd":`+mustJSONString(t, wsDir)+`,"sandbox":"none","schedule":{"cadence":"interval","every_min":60},"timezone":"UTC","destination":{"type":"none"},"enabled":false}`, ownerToken, nil)
	status(t, w, 200)
	var task automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.ID == "" {
		t.Fatalf("create scheduled task: %v (%s)", err, w.Body.String())
	}
	w = call(t, handler, "GET", stListPath, "", viewerToken, nil)
	status(t, w, 200)
	var tasks []automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &tasks); err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("unexpected scheduled tasks list: %v (%s)", err, w.Body.String())
	}

	stRunPath := "/api/v1/scheduled-tasks/" + task.ID + "/run"
	status(t, call(t, handler, "POST", stRunPath, `{}`, viewerToken, nil), 403)
	w = call(t, handler, "POST", stRunPath, `{}`, ownerToken, nil)
	status(t, w, 200)
	var stRun automation.ScheduledTaskRun
	if err := json.Unmarshal(w.Body.Bytes(), &stRun); err != nil || stRun.ID == "" {
		t.Fatalf("manual scheduled task run: %v (%s)", err, w.Body.String())
	}
	if stRun.Trigger != "manual" {
		t.Fatalf("unexpected scheduled task run trigger: %+v", stRun)
	}
	stDeadline := time.Now().Add(5 * time.Second)
	for {
		w = call(t, handler, "GET", "/api/v1/scheduled-tasks/"+task.ID+"/runs", "", viewerToken, nil)
		status(t, w, 200)
		var runs []automation.ScheduledTaskRun
		if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
			t.Fatal(err)
		}
		if len(runs) > 0 && runs[0].ID == stRun.ID && runs[0].Status == "ok" {
			if runs[0].Delivered {
				t.Fatalf("destination=none task unexpectedly delivered: %+v", runs[0])
			}
			break
		}
		if len(runs) > 0 && runs[0].Status == "error" {
			t.Fatalf("manual shell scheduled task failed: %+v", runs[0])
		}
		if time.Now().After(stDeadline) {
			t.Fatalf("manual shell scheduled task did not complete: %+v", runs)
		}
		time.Sleep(25 * time.Millisecond)
	}
	w = call(t, handler, "GET", "/api/v1/scheduled-tasks/runs/"+stRun.ID+"/report", "", viewerToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "# Synthetic Task OK") {
		t.Fatalf("unexpected scheduled task report: %q", w.Body.String())
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
