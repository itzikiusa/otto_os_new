package runtime

import (
	"context"
	"otto/internal/identity"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
	"testing"
)

func metaRequest(t *testing.T, o HostOptions) MetaTurnRequest {
	t.Helper()
	ctx := context.Background()
	u, e := identity.New(o.Store).Create(ctx, "private-meta-user", "fixture", "User", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(o.Store).Create(ctx, "private-meta", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws.ID, Name: "meta", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := o.Repository.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: row.ID, WorkspaceID: ws.ID, Name: "planner", Provider: "claude", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	return MetaTurnRequest{Workspace: ws, User: u, SwarmID: row.ID, AgentID: agent.ID, Provider: "claude", Kind: "plan", Title: "private planner", CWD: ws.RootPath, Prompt: "private fixture", TranscriptOK: swarm.PlanOK}
}
func TestActualMetaTurnCanceledAndAbortedNeverCreatesSessionOrRow(t *testing.T) {
	o, _ := hostFixture(t)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	req := metaRequest(t, o)
	cancel := control.Detached()
	cancel.Signal()
	if reply, id := h.RunSwarmAgent(context.Background(), req, cancel); reply != nil || id != "" {
		t.Fatal(reply, id)
	}
	if e = o.Repository.SetSwarmStatus(context.Background(), req.SwarmID, "aborted"); e != nil {
		t.Fatal(e)
	}
	if reply, id := h.RunSwarmAgent(context.Background(), req, control.Detached()); reply != nil || id != "" {
		t.Fatal(reply, id)
	}
	rows, e := o.Repository.ListRuns(context.Background(), swarmrepo.RunFilter{SwarmID: &req.SwarmID})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestActualMetaTurnClosedManagerFailsAttemptsAndSettlesRealRow(t *testing.T) {
	o, _ := hostFixture(t)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	req := metaRequest(t, o)
	if _, _, e = o.Manager.ShutdownForRestart(context.Background()); e != nil {
		t.Fatal(e)
	}
	cancel := control.Detached()
	reply, id := h.RunSwarmAgent(context.Background(), req, cancel)
	if reply != nil || id == "" {
		t.Fatal(reply, id)
	}
	row, e := o.Repository.GetRun(context.Background(), id)
	if e != nil || row.Status != "error" || row.Error == nil || *row.Error != "create-failed" || row.StartedAt == nil || row.FinishedAt == nil || row.SessionID != nil || len(cancel.Sessions()) != 0 {
		t.Fatal(row, e)
	}
	if e = h.CloseContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	if reply, id = h.RunSwarmAgent(context.Background(), req, control.Detached()); reply != nil || id != "" {
		t.Fatal("closed runtime admitted", reply, id)
	}
}
