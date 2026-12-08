package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/agentrun"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"sync/atomic"
	"testing"
)

func TestTaskAttemptLifecycleGatePrecedesCreateAndCannotReviveStoppedRun(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: r.Workspace.ID, SwarmID: r.SwarmID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	req := TaskAttemptRequest{WorkspaceID: r.Workspace.ID, AgentID: r.AgentID, Owner: swarm.TurnSessionForActingUser(r.User.ID), Provider: r.Provider, CWD: r.CWD, Title: r.Title, Meta: json.RawMessage(`{"swarm_id":"` + r.SwarmID + `"}`), Prompt: r.Prompt, OutPath: t.TempDir() + "/out", RunID: run.ID}
	var flag atomic.Bool
	flag.Store(true)
	if got := h.runTaskAttempt(ctx, req, &flag); got.Reason != agentrun.Stopped || got.SessionID != nil {
		t.Fatal(got)
	}
	flag.Store(false)
	_, e = o.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("stopped")})
	if e != nil {
		t.Fatal(e)
	}
	if got := h.runTaskAttempt(ctx, req, &flag); got.Reason != agentrun.Stopped || got.SessionID != nil {
		t.Fatal(got)
	}
	rows, e := o.Manager.ListByWorkspace(ctx, r.Workspace.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestTaskAttemptClosedActualManagerReturnsCreateFailedWithoutSpawn(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: r.Workspace.ID, SwarmID: r.SwarmID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = o.Manager.ShutdownForRestart(ctx); e != nil {
		t.Fatal(e)
	}
	got := h.runTaskAttempt(ctx, TaskAttemptRequest{WorkspaceID: r.Workspace.ID, AgentID: r.AgentID, Owner: swarm.TurnSessionForActingUser(r.User.ID), Provider: r.Provider, CWD: r.CWD, Meta: json.RawMessage(`{"swarm_id":"` + r.SwarmID + `"}`), RunID: run.ID}, new(atomic.Bool))
	if got.Reason != agentrun.CreateFailed || got.SessionID != nil {
		t.Fatal(got)
	}
	row, e := o.Repository.GetRun(ctx, run.ID)
	if e != nil || row.SessionID != nil || row.Status != "queued" {
		t.Fatal(row, e)
	}
}
func TestFindAgentSessionNeverReusesAnotherPersonsCredentialIdentity(t *testing.T) {
	o, store := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	repo := sessionsrepo.New(store)
	create := func(owner string) sessionmodel.Session {
		v, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: r.Workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private", CWD: r.CWD, CreatedBy: owner, Meta: json.RawMessage(`{"agent_id":"` + r.AgentID + `"}`)})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	person, e := identity.New(store).Create(ctx, "foreign-task-person", "fixture", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	foreign := create(person.ID)
	if id := h.FindAgentSession(ctx, r.Workspace.ID, r.AgentID, r.User.ID); id != nil {
		t.Fatal("foreign credential selected", *id, foreign.ID)
	}
	own := create(r.User.ID)
	if id := h.FindAgentSession(ctx, r.Workspace.ID, r.AgentID, r.User.ID); id == nil || *id != own.ID {
		t.Fatal(id, own.ID)
	}
	if _, e = store.Writer.Exec(`UPDATE sessions SET status='exited' WHERE id=?`, own.ID); e != nil {
		t.Fatal(e)
	}
	if id := h.FindAgentSession(ctx, r.Workspace.ID, r.AgentID, r.User.ID); id != nil {
		t.Fatal("retired session selected", *id)
	}
}
