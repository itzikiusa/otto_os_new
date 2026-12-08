package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/personalagentsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

// TestIntegratedPersonalAgentsListIncludeDetailsAndRecoveredFailedRetryProof
// ties the installed UI's primary Personal Agents hydration call
// (GET /api/v1/workspaces/{id}/personal-agents?include_details=true) directly
// to the mounted Wails Go backend's single-snapshot batched lookup, and
// verifies recovered failed routine visibility + local retry settlement
// without contacting any external provider.
func TestIntegratedPersonalAgentsListIncludeDetailsAndRecoveredFailedRetryProof(t *testing.T) {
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
	owner, token := seedAccount(t, f, "p43-owner", false)
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "P43 Details Retry WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, owner.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}

	// Create two fresh agents: one with 1 schedule (no explicit autonomy row yet),
	// one with 0 schedules (to verify non-nil empty schedules/goals/rules arrays).
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"P43 Bridge Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, token, nil)
	status(t, w, 200)
	var agent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	w = call(t, handler, "POST", "/api/v1/personal-agents/"+agent.ID+"/schedules", `{"schedule":{"cadence":"daily","at":"09:00"},"timezone":"UTC","directive":"# Bridge brief\nDaily check","enabled":true}`, token, nil)
	status(t, w, 200)
	var sched personalagentsrepo.PersonalAgentSchedule
	if err := json.Unmarshal(w.Body.Bytes(), &sched); err != nil {
		t.Fatal(err)
	}

	w = call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"P43 Idle Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, token, nil)
	status(t, w, 200)
	var idleAgent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &idleAgent); err != nil {
		t.Fatal(err)
	}

	// 1. Plain GET omits schedules & autonomy.
	w = call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/personal-agents", "", token, nil)
	status(t, w, 200)
	var plain []map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &plain); err != nil || len(plain) < 2 {
		t.Fatalf("plain list failed: %v (%s)", err, w.Body.String())
	}
	if _, hasSched := plain[0]["schedules"]; hasSched {
		t.Fatalf("plain list unexpectedly included schedules: %+v", plain[0])
	}
	if _, hasAuto := plain[0]["autonomy"]; hasAuto {
		t.Fatalf("plain list unexpectedly included autonomy: %+v", plain[0])
	}

	// 2. ?include_details=true returns flattened PersonalAgent + autonomy + schedules
	//    from a single read-transaction snapshot (decode raw keys and PersonalAgent
	//    separately because PersonalAgent implements custom UnmarshalJSON).
	w = call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/personal-agents?include_details=true", "", token, nil)
	status(t, w, 200)
	var rawItems []json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &rawItems); err != nil {
		t.Fatalf("include_details raw array decode: %v (%s)", err, w.Body.String())
	}
	foundMain, foundIdle := false, false
	for _, raw := range rawItems {
		var a personalagentsrepo.PersonalAgent
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatalf("decode embedded PersonalAgent: %v (%s)", err, string(raw))
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode sibling keys: %v", err)
		}
		autoRaw, okAuto := env["autonomy"]
		schedRaw, okSched := env["schedules"]
		if !okAuto || !okSched {
			t.Fatalf("include_details missing sibling keys for %s: keys=%v", a.ID, env)
		}
		var auto personalagentsrepo.AgentAutonomy
		if err := json.Unmarshal(autoRaw, &auto); err != nil {
			t.Fatalf("decode autonomy for %s: %v (%s)", a.ID, err, string(autoRaw))
		}
		if auto.Goals == nil || auto.Rules == nil {
			t.Fatalf("autonomy config arrays must be non-nil for %s: %+v", a.ID, auto)
		}
		var scheds []personalagentsrepo.PersonalAgentSchedule
		if err := json.Unmarshal(schedRaw, &scheds); err != nil {
			t.Fatalf("decode schedules for %s: %v (%s)", a.ID, err, string(schedRaw))
		}
		if scheds == nil {
			t.Fatalf("schedules array must be non-nil JSON [] for %s", a.ID)
		}
		if a.ID == agent.ID {
			foundMain = true
			if auto.Primary || auto.Proactive.Enabled {
				t.Fatalf("fresh agent autonomy defaults unexpected: %+v", auto)
			}
			if len(scheds) != 1 || scheds[0].ID != sched.ID || !strings.HasPrefix(scheds[0].Directive, "# Bridge brief") {
				t.Fatalf("include_details schedules mismatch for %s: %+v", a.ID, scheds)
			}
		}
		if a.ID == idleAgent.ID {
			foundIdle = true
			if len(scheds) != 0 {
				t.Fatalf("expected 0 schedules for idleAgent, got %+v", scheds)
			}
		}
	}
	if !foundMain || !foundIdle {
		t.Fatalf("missing expected agents in include_details response: foundMain=%v foundIdle=%v", foundMain, foundIdle)
	}

	// 3. Persist autonomy (primary=true) and verify batched snapshot reflects updated autonomy.
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/autonomy", `{"primary":true}`, token, nil), 200)
	w = call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/personal-agents?include_details=true", "", token, nil)
	status(t, w, 200)
	rawItems = nil
	if err := json.Unmarshal(w.Body.Bytes(), &rawItems); err != nil {
		t.Fatal(err)
	}
	sawPrimary := false
	for _, raw := range rawItems {
		var a personalagentsrepo.PersonalAgent
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatal(err)
		}
		if a.ID != agent.ID {
			continue
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		var auto personalagentsrepo.AgentAutonomy
		if err := json.Unmarshal(env["autonomy"], &auto); err != nil {
			t.Fatal(err)
		}
		sawPrimary = auto.Primary
	}
	if !sawPrimary {
		t.Fatalf("include_details did not return saved primary=true autonomy for %s", agent.ID)
	}

	// 4. Simulate interrupted running routine run -> ReapRunning recovers it to status=error -> retry under current workspace settles ok.
	repo := personalagentsrepo.New(f.store)
	interrupted, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{
		AgentID:     agent.ID,
		ScheduleID:  &sched.ID,
		WorkspaceID: ws.ID,
		Trigger:     "schedule",
	})
	if err != nil {
		t.Fatal(err)
	}
	reaped, err := repo.ReapRunning(ctx)
	if err != nil || reaped != 1 {
		t.Fatalf("ReapRunning = %d, %v (want 1)", reaped, err)
	}
	w = call(t, handler, "GET", "/api/v1/personal-agents/"+agent.ID+"/runs", "", token, nil)
	status(t, w, 200)
	var afterReap []personalagentsrepo.PersonalAgentRun
	if err := json.Unmarshal(w.Body.Bytes(), &afterReap); err != nil || len(afterReap) != 1 {
		t.Fatalf("runs after reap: %v (%s)", err, w.Body.String())
	}
	if afterReap[0].ID != interrupted.ID || afterReap[0].Status != "error" || afterReap[0].Error == nil || !strings.Contains(*afterReap[0].Error, "interrupted by daemon restart") {
		t.Fatalf("recovered run state unexpected: %+v", afterReap[0])
	}
	status(t, call(t, handler, "GET", "/api/v1/personal-agents/runs/"+interrupted.ID+"/report", "", token, nil), 404)

	// Retry the same routine locally (OTTO_E2E=1, zero provider calls) -> distinct ID settles ok with readable report.
	w = call(t, handler, "POST", "/api/v1/personal-agents/"+agent.ID+"/run", `{"schedule_id":"`+sched.ID+`"}`, token, nil)
	status(t, w, 200)
	var retryRun personalagentsrepo.PersonalAgentRun
	if err := json.Unmarshal(w.Body.Bytes(), &retryRun); err != nil || retryRun.ID == interrupted.ID {
		t.Fatalf("retry run invalid: %+v (%v)", retryRun, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		w = call(t, handler, "GET", "/api/v1/personal-agents/"+agent.ID+"/runs", "", token, nil)
		status(t, w, 200)
		var runs []personalagentsrepo.PersonalAgentRun
		if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
			t.Fatal(err)
		}
		if len(runs) == 2 && runs[0].ID == retryRun.ID && runs[0].Status == "ok" && runs[0].ReportRel != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry run did not settle ok: %+v", runs)
		}
		time.Sleep(25 * time.Millisecond)
	}
	w = call(t, handler, "GET", "/api/v1/personal-agents/runs/"+retryRun.ID+"/report", "", token, nil)
	status(t, w, 200)
	if strings.TrimSpace(w.Body.String()) == "" {
		t.Fatal("retry report empty")
	}
}
