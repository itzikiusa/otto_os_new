package automation

import (
	"context"
	"otto/internal/meta"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGoalRoleCompleteSourceEnvelopes(t *testing.T) {
	for _, v := range []struct {
		text string
		ok   bool
	}{{`{"result":"partial`, false}, {`{}`, false}, {`{"result":"  "}`, false}, {`{"result":"complete"}`, true}, {`{"result":"a","overflow":1e999}`, false}, {`{"result":null}`, false}, {`{"result":"old","result":"new"}`, true}} {
		if validGoalRoleResult(v.text) != v.ok {
			t.Fatal(v)
		}
	}
}
func goalRolesFixture(t *testing.T) (*GoalRoles, *GoalLoopsRepo, GoalLoop) {
	t.Helper()
	_, o := scheduledServiceFixture(t)
	repo := NewGoalLoopsRepo(o.Tasks.store)
	loop, e := repo.Create(context.Background(), NewGoalLoop{WorkspaceID: "ws", Name: "private goal", RepoPath: t.TempDir(), CreatedBy: "owner", Definition: GoalLoopDefinition{Title: "private goal"}, Limits: DefaultGoalLoopLimits(), Config: DefaultGoalLoopConfig()})
	must(t, e)
	catalog := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) { return filepath.Join(o.DataDir, "private-home"), key == "HOME" }, ResolvesOnPath: func(string) bool { return false }})
	service, e := NewGoalRoles(context.Background(), GoalRoleOptions{Goals: repo, Manager: o.Manager, Runs: o.Runs, Providers: o.Providers, Workspaces: o.Workspaces, Registry: NewGoalRegistry(), ProviderRegistry: catalog, TempDir: t.TempDir()})
	must(t, e)
	t.Cleanup(service.Close)
	return service, repo, loop
}
func TestGoalRoleBoundInterruptionPersistsAppendedSlotWithoutStartingProcess(t *testing.T) {
	service, repo, loop := goalRolesFixture(t)
	iter, e := repo.AddIteration(context.Background(), loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	control := NewGoalControl()
	control.Interrupted.Store(true)
	service.o.Registry.replace(loop.ID, control)
	_, e = service.Run(context.Background(), loop, iter.ID, "Planner", loop.Config.Planner, "private prompt", loop.RepoPath, time.Second)
	if e == nil || !strings.Contains(e.Error(), "review cancelled") {
		t.Fatal(e)
	}
	row, e := repo.GetIteration(context.Background(), loop.ID, 1)
	must(t, e)
	if len(row.Agents) != 2 || row.Agents[0].Name != "Executor" || row.Agents[0].Status != "pending" || row.Agents[1].Name != "Planner" || row.Agents[1].Status != "error" || row.Agents[1].SessionID != nil {
		t.Fatal(row.Agents)
	}
	var sessions int
	must(t, repo.store.Reader.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions))
	if sessions != 0 {
		t.Fatal("interrupted role started a session", sessions)
	}
	service.Close()
	if _, e = service.Run(context.Background(), loop, iter.ID, "Evaluator", loop.Config.Evaluator, "p", loop.RepoPath, time.Second); e == nil {
		t.Fatal("closed role service admitted work")
	}
}
func TestGoalRoleInvalidOwnerFailsBeforeAppendingSlot(t *testing.T) {
	service, repo, loop := goalRolesFixture(t)
	loop.CreatedBy = "missing-private-owner"
	iter, e := repo.AddIteration(context.Background(), loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	if _, e = service.Run(context.Background(), loop, iter.ID, "Planner", loop.Config.Planner, "p", loop.RepoPath, time.Second); e == nil {
		t.Fatal("missing real owner accepted")
	}
	row, e := repo.GetIteration(context.Background(), loop.ID, 1)
	must(t, e)
	if len(row.Agents) != 1 {
		t.Fatal("lookup error modified role slots", row.Agents)
	}
}
