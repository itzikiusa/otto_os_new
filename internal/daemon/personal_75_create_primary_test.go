package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
	"testing"
)

// TestIntegratedPersonalAgentCreateWithPrimaryFlagSetsOwnerPrimary verifies
// the high-frequency installed UI create path (AgentQuickCreate & AgentEditSheet
// sending primary: true on POST /api/v1/workspaces/{id}/personal-agents):
//   - primary=true persists autonomy.primary=true for the newly created agent;
//   - creating a second primary=true agent by the same owner in the same
//     workspace transfers primary ownership cleanly without affecting another
//     owner's primary agent.
func TestIntegratedPersonalAgentCreateWithPrimaryFlagSetsOwnerPrimary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := integrated(t, nil)
	handler := f.app.handler
	alice, aliceToken := seedAccount(t, f, "p75-alice", false)
	bob, bobToken := seedAccount(t, f, "p75-bob", false)

	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "P75 Primary Create WS", t.TempDir(), alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, alice.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, bob.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(f.store)
	for _, uid := range []string{alice.ID, bob.ID} {
		if err := grants.SetGrants(ctx, uid, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}

	// Alice creates first primary agent.
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"Alice Main 1","provider":"codex","delivery":{"type":"none"},"enabled":true,"primary":true}`, aliceToken, nil)
	status(t, w, 200)
	var a1 personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &a1); err != nil {
		t.Fatal(err)
	}
	// Seed custom autonomy (proactive, goals, rules) on Alice Main 1 before transferring primary.
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+a1.ID+"/autonomy", `{"primary":true,"proactive":{"enabled":true,"runs_per_day":6,"max_minutes":20},"goals":[{"text":"Watch queue depth","enabled":true}],"rules":[{"text":"Never push to main"}]}`, aliceToken, nil), 200)

	// Bob creates his own primary agent in the same workspace.
	w = call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"Bob Main","provider":"codex","delivery":{"type":"none"},"enabled":true,"primary":true}`, bobToken, nil)
	status(t, w, 200)
	var b1 personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &b1); err != nil {
		t.Fatal(err)
	}
	// Alice creates a second primary agent -> replaces Alice's primary only, leaving Bob's primary intact.
	w = call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"Alice Main 2","provider":"codex","delivery":{"type":"none"},"enabled":true,"primary":true}`, aliceToken, nil)
	status(t, w, 200)
	var a2 personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &a2); err != nil {
		t.Fatal(err)
	}

	checkPrimary := func(agentID, tok string) bool {
		t.Helper()
		w := call(t, handler, "GET", "/api/v1/personal-agents/"+agentID+"/autonomy", "", tok, nil)
		status(t, w, 200)
		var auto personalagentsrepo.AgentAutonomy
		if err := json.Unmarshal(w.Body.Bytes(), &auto); err != nil {
			t.Fatal(err)
		}
		return auto.Primary
	}
	// Verify Alice Main 1 lost primary=true ONLY, preserving its proactive, goals, and rules verbatim.
	w = call(t, handler, "GET", "/api/v1/personal-agents/"+a1.ID+"/autonomy", "", aliceToken, nil)
	status(t, w, 200)
	var a1Auto personalagentsrepo.AgentAutonomy
	if err := json.Unmarshal(w.Body.Bytes(), &a1Auto); err != nil {
		t.Fatal(err)
	}
	if a1Auto.Primary || !a1Auto.Proactive.Enabled || a1Auto.Proactive.RunsPerDay != 6 || a1Auto.Proactive.MaxMinutes != 20 || len(a1Auto.Goals) != 1 || a1Auto.Goals[0].Text != "Watch queue depth" || len(a1Auto.Rules) != 1 || a1Auto.Rules[0].Text != "Never push to main" {
		t.Fatalf("primary transfer unintentionally reset/migrated prior autonomy: %+v", a1Auto)
	}
	if !checkPrimary(a2.ID, aliceToken) {
		t.Fatal("Alice's new primary agent should have primary=true")
	}
	if !checkPrimary(b1.ID, bobToken) {
		t.Fatal("Bob's primary agent should remain primary=true")
	}
}
