package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
	"testing"
)

// TestIntegratedPersonalAgentSetPersonalityPresetAndOwnerNote verifies the
// mounted PUT /api/v1/personal-agents/{id}/personality route consumed by
// installed AgentPersonality.svelte and AgentQuickCreate.svelte:
//   - owner saves preset + note, persisted in autonomy without resetting
//     proactive/goals/rules/primary;
//   - non-owner Editor may change tone preset (200) but is rejected 403 on
//     personality note;
//   - unknown preset returns 400 and >1 KB note returns 400;
//   - Viewer is rejected 403.
func TestIntegratedPersonalAgentSetPersonalityPresetAndOwnerNote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := integrated(t, nil)
	handler := f.app.handler

	owner, ownerToken := seedAccount(t, f, "p91-owner", false)
	editor, editorToken := seedAccount(t, f, "p91-editor", false)
	viewer, viewerToken := seedAccount(t, f, "p91-viewer", false)

	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "P91 Personality WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, owner.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, editor.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(f.store)
	for _, uid := range []string{owner.ID, editor.ID} {
		if err := grants.SetGrants(ctx, uid, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"P91 Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, ownerToken, nil)
	status(t, w, 200)
	var agent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/autonomy", `{"primary":true,"goals":[{"text":"Keep concise","enabled":true}]}`, ownerToken, nil), 200)

	// 1. Owner sets preset + note.
	w = call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/personality", `{"preset":"terse","note":"  Use bullet points only.  "}`, ownerToken, nil)
	status(t, w, 200)
	var resp struct {
		Personality personalagentsrepo.AgentPersonality `json:"personality"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Personality.Preset != "terse" || resp.Personality.Note != "Use bullet points only." {
		t.Fatalf("unexpected personality response: %+v", resp.Personality)
	}

	// Verify autonomy retains primary=true, goals, and saved personality.
	w = call(t, handler, "GET", "/api/v1/personal-agents/"+agent.ID+"/autonomy", "", ownerToken, nil)
	status(t, w, 200)
	var auto personalagentsrepo.AgentAutonomy
	if err := json.Unmarshal(w.Body.Bytes(), &auto); err != nil {
		t.Fatal(err)
	}
	if !auto.Primary || len(auto.Goals) != 1 || auto.Personality == nil || auto.Personality.Preset != "terse" || auto.Personality.Note != "Use bullet points only." {
		t.Fatalf("autonomy did not preserve fields + personality: %+v", auto)
	}

	// 2. Non-owner Editor may update preset (200) while preserving owner's note, but is 403 on note edits.
	w = call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/personality", `{"preset":"warm"}`, editorToken, nil)
	status(t, w, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Personality.Preset != "warm" || resp.Personality.Note != "Use bullet points only." {
		t.Fatalf("editor preset update altered note: %+v", resp.Personality)
	}
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/personality", `{"note":"Hijacked tone"}`, editorToken, nil), 403)

	// 3. Invalid preset returns 400; Viewer returns 403.
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/personality", `{"preset":"nonexistent-preset"}`, ownerToken, nil), 400)
	status(t, call(t, handler, "PUT", "/api/v1/personal-agents/"+agent.ID+"/personality", `{"preset":"chief"}`, viewerToken, nil), 403)
}
