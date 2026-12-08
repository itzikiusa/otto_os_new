package personalagentshttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
)

func TestResetPreservesSavedDataWhenMemoryCannotBeRead(t *testing.T) {
	f := httpFixtureNew(t)
	ctx := t.Context()
	owner, token := f.member(t, "reset-fault-owner", workspaces.Editor)
	input := personalagentsrepo.NewPersonalAgentDefaults(f.workspace.ID, "Reset Fault Fixture")
	input.CreatedBy = &owner.ID
	agent, err := f.h.o.Agents.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	root, err := f.engine.AgentDirectory(agent)
	if err != nil {
		t.Fatal(err)
	}
	memoryPath := filepath.Join(root, "memory", "notes.md")
	reportPath := filepath.Join(root, "reports", "settled.md")
	invalidMemory := []byte{0xff}
	const report = "Synthetic settled report"
	for file, content := range map[string][]byte{memoryPath: invalidMemory, reportPath: []byte(report)} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run, err := f.h.o.Agents.CreateRun(ctx, personalagentsrepo.NewAgentRun{
		AgentID: agent.ID, WorkspaceID: f.workspace.ID, Trigger: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.h.o.Agents.FinishRun(ctx, run.ID, personalagentsrepo.FinishAgentRun{
		Status: "ok", ReportPath: &reportPath,
	}); err != nil {
		t.Fatal(err)
	}
	schedule, err := f.h.o.Agents.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{
		AgentID: agent.ID, Schedule: json.RawMessage(`{"cadence":"interval","every_min":15}`),
		Timezone: "UTC", Directive: "Synthetic schedule", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	endpoint := "/api/v1/personal-agents/" + agent.ID + "/reset"
	w := f.call(t, http.MethodPost, endpoint, jsonBody(map[string]any{"confirm": agent.Name}), token)
	expect(t, w, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), "agent memory must be UTF-8 text") {
		t.Fatalf("expected the memory read to fail, got %s", w.Body.String())
	}

	runs, err := f.h.o.Agents.ListRuns(ctx, agent.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID || runs[0].Status != "ok" {
		t.Errorf("failed reset changed the saved run: count=%d err=%v", len(runs), err)
	}
	schedules, err := f.h.o.Agents.ListSchedules(ctx, agent.ID)
	if err != nil || len(schedules) != 1 || schedules[0].ID != schedule.ID || !schedules[0].Enabled {
		t.Errorf("failed reset changed the saved schedule: count=%d err=%v", len(schedules), err)
	}
	if content, err := os.ReadFile(reportPath); err != nil || string(content) != report {
		t.Errorf("failed reset changed the saved report: %v", err)
	}
	if content, err := os.ReadFile(memoryPath); err != nil || !bytes.Equal(content, invalidMemory) {
		t.Errorf("failed reset changed the original memory: %v", err)
	}
}
