package swarm

import (
	"context"
	"encoding/json"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/swarmrepo"
	"testing"
)

func TestSourceActingUserOriginsEditorsAndCycleBound(t *testing.T) {
	store, repo, row := presetRepository(t)
	ctx := context.Background()
	people := identity.New(store)
	first, e := people.Create(ctx, "private-first", "fixture", "First", false)
	if e != nil {
		t.Fatal(e)
	}
	second, e := people.Create(ctx, "private-second", "fixture", "Second", false)
	if e != nil {
		t.Fatal(e)
	}
	project, e := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, Name: "p", CreatedBy: first.ID})
	if e != nil {
		t.Fatal(e)
	}
	makeTask := func(creator string, parent *string) swarmrepo.SwarmTask {
		v, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: row.ID, WorkspaceID: row.WorkspaceID, Title: "private", Status: "todo", Priority: "medium", ParentTaskID: parent, DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), CreatedBy: creator})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	parent := makeTask(first.ID, nil)
	child := makeTask("agent-id", &parent.ID)
	if got := ActingUser(ctx, repo, row, &project, &child); got != first.ID {
		t.Fatal("originator walk", got)
	}
	if _, e = store.Writer.Exec(`UPDATE swarm_tasks SET prompt_updated_by=?,prompt_updated_at='2026-10-20T10:00:00Z' WHERE id=?`, second.ID, parent.ID); e != nil {
		t.Fatal(e)
	}
	if got := ActingUser(ctx, repo, row, &project, &child); got != second.ID {
		t.Fatal("task editor", got)
	}
	if _, e = store.Writer.Exec(`UPDATE swarm_projects SET prompt_updated_by=?,prompt_updated_at='2026-10-20T11:00:00Z' WHERE id=?`, first.ID, project.ID); e != nil {
		t.Fatal(e)
	}
	if got := ActingUser(ctx, repo, row, &project, &child); got != first.ID {
		t.Fatal("latest project editor", got)
	}
	if _, e = store.Writer.Exec(`UPDATE swarms SET prompt_updated_by=?,prompt_updated_at='2026-10-20T12:00:00Z' WHERE id=?`, second.ID, row.ID); e != nil {
		t.Fatal(e)
	}
	owner := ResolveTurnSession(ctx, repo, row, &project, &child)
	if owner.Creator != second.ID || owner.ReuseUser != second.ID {
		t.Fatal("reuse/create authority diverged", owner)
	}
	// A non-person editor is ignored; absent project/task ultimately falls back
	// to the source swarm creator, even when that fallback isn't a current user.
	if _, e = store.Writer.Exec(`UPDATE swarms SET prompt_updated_by='agent-id' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	if got := ActingUser(ctx, repo, row, nil, nil); got != row.CreatedBy {
		t.Fatal("fallback", got)
	}
	cycle := makeTask("agent-id", nil)
	if _, e = store.Writer.Exec(`UPDATE swarm_tasks SET parent_task_id=? WHERE id=?`, cycle.ID, cycle.ID); e != nil {
		t.Fatal(e)
	}
	cycle.ParentTaskID = &cycle.ID
	if got := ActingUser(ctx, repo, row, nil, &cycle); got != row.CreatedBy {
		t.Fatal("cycle bound", got)
	}
}
func TestSourceReuseNeverCrossesActingUserOrAgent(t *testing.T) {
	row := sessionmodel.Session{Kind: sessionmodel.Agent, Status: sessionmodel.Idle, CreatedBy: "person", Meta: json.RawMessage(`{"agent_id":"agent"}`)}
	if !ReusableFor(row, "agent", "person") {
		t.Fatal("source idle retained session")
	}
	for _, change := range []func(*sessionmodel.Session){func(s *sessionmodel.Session) { s.CreatedBy = "other" }, func(s *sessionmodel.Session) { s.Archived = true }, func(s *sessionmodel.Session) { s.Status = sessionmodel.Exited }, func(s *sessionmodel.Session) { s.Kind = sessionmodel.Connection }, func(s *sessionmodel.Session) { s.Meta = json.RawMessage(`{"agent_id":1}`) }} {
		v := row
		change(&v)
		if ReusableFor(v, "agent", "person") {
			t.Fatal("foreign/retired session reused", v)
		}
	}
}
