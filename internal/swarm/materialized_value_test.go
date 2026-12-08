package swarm

import (
	"context"
	"encoding/json"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"testing"
)

func TestSourceSelectedValueEqualityDoesNotParseProjectionAgain(t *testing.T) {
	store, repo, row := presetRepository(t)
	ctx := context.Background()
	service, e := NewService(ServiceOptions{Store: store, Repository: repo, Control: control.New()})
	if e != nil {
		t.Fatal(e)
	}
	project, e := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, Name: "p", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	task, e := service.CreateTask(ctx, project, "u", CreateTaskReq{Title: "t"})
	if e != nil {
		t.Fatal(e)
	}
	raw := json.RawMessage(`[8.016964310355091e-172]`)
	if _, e = store.Writer.Exec(`UPDATE swarm_tasks SET labels_json=? WHERE id=?`, string(raw), task.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = service.UpdateTask(ctx, task.ID, UpdateTaskReq{Labels: &raw}, "false-editor"); e != nil {
		t.Fatal(e)
	}
	stamp, e := repo.PromptEdit(ctx, swarmrepo.PromptTask, task.ID)
	if e != nil || stamp != nil {
		t.Fatal("equal source Values acquired false prompt authority", stamp, e)
	}
}
func TestSourcePresetRetainsSelectedConfigValueBits(t *testing.T) {
	store, repo, row := presetRepository(t)
	ctx := context.Background()
	if _, e := store.Writer.Exec(`UPDATE swarms SET config_json='{"n":8.016964310355091e-172}' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	row, e := repo.GetSwarm(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = InstantiatePreset(ctx, repo, row, "u", "engineering-squad", nil, "claude"); e != nil {
		t.Fatal(e)
	}
	var raw string
	if e = store.Reader.QueryRowContext(ctx, `SELECT config_json FROM swarms WHERE id=?`, row.ID).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal([]byte(raw), &fields); e != nil {
		t.Fatal(e)
	}
	if string(fields["n"]) != "8.016964310355092e-172" {
		t.Fatal("selected config Value parsed again", raw)
	}
}
