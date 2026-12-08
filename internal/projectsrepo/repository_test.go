package projectsrepo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/projectsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func commonFixture(t *testing.T) (*state.Store, *projectsrepo.Repository) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "common.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,created_at)VALUES('user','user','x','User','2026-01-01T00:00:00Z'),('other','other','x','Other','2026-01-01T00:00:00Z');INSERT INTO workspaces(id,name,root_path,created_at)VALUES('one','one','/tmp','2026-01-01T00:00:00Z'),('two','two','/tmp','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	return s, projectsrepo.New(s)
}
func input() projectsrepo.ProjectInput {
	return projectsrepo.ProjectInput{Name: "Shared release", GoalMD: "Ship the release", InstructionsMD: "Run focused tests", References: []string{"vault://guide"}, MemoryMD: "Use UTC"}
}
func createCommon(t *testing.T, r *projectsrepo.Repository, ws string) projectsrepo.Project {
	t.Helper()
	p, e := r.Create(context.Background(), ws, "user", input())
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func requireKind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var c core.Error
	if !errors.As(e, &c) || c.Kind != k {
		t.Fatal(e, k)
	}
}
func TestSourceProjectsShareSwarmIdentityPreserveExecutionFields(t *testing.T) {
	s, r := commonFixture(t)
	ctx := context.Background()
	swarm := swarmrepo.New(s)
	goal, path := "goal", "/repo"
	old, e := swarm.CreateProject(ctx, swarmrepo.NewProject{SwarmID: "team", WorkspaceID: "one", Name: "Existing", Description: "old", RepoPath: &path, GoalMD: &goal, OrderIdx: 4, CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	shared, e := r.Get(ctx, old.ID)
	if e != nil || shared.SwarmID == nil || *shared.SwarmID != "team" {
		t.Fatal(shared, e)
	}
	updated, e := r.Update(ctx, old.ID, input(), shared.ContextVersion)
	if e != nil || updated.ID != old.ID {
		t.Fatal(updated, e)
	}
	still, e := swarm.GetProject(ctx, old.ID)
	if e != nil || still.SwarmID != "team" || still.OrderIdx != 4 {
		t.Fatal(still, e)
	}
	standalone := createCommon(t, r, "one")
	if standalone.SwarmID != nil {
		t.Fatal(standalone)
	}
	list, e := r.List(ctx, "one")
	if e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
	execution, e := swarm.ListProjects(ctx, "team")
	if e != nil || len(execution) != 1 {
		t.Fatal(execution, e)
	}
	_, e = r.Update(ctx, old.ID, input(), shared.ContextVersion)
	requireKind(t, e, core.Conflict)
}
func TestSourceProjectContextWorkspaceAndProviderIndependentMembership(t *testing.T) {
	s, r := commonFixture(t)
	ctx := context.Background()
	p := createCommon(t, r, "one")
	repo := sessionsrepo.New(s)
	meta := json.RawMessage(fmt.Sprintf(`{"project_id":%q}`, p.ID))
	contextText, e := repo.ProjectContext(ctx, "one", meta)
	if e != nil || contextText == nil {
		t.Fatal(contextText, e)
	}
	for _, expected := range []string{"Shared release", "Ship the release", "Run focused tests", "vault://guide", "Use UTC"} {
		if !strings.Contains(*contextText, expected) {
			t.Fatal(expected, *contextText)
		}
	}
	_, e = repo.ProjectContext(ctx, "two", meta)
	requireKind(t, e, core.Forbidden)
	_, e = repo.ProjectContext(ctx, "one", json.RawMessage(`{"project_id":5}`))
	requireKind(t, e, core.Invalid)
	none, e := repo.ProjectContext(ctx, "one", json.RawMessage(`{}`))
	if e != nil || none != nil {
		t.Fatal(none, e)
	}
	for _, provider := range []string{"claude", "codex", "shell"} {
		row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "one", Kind: sessionmodel.Agent, Provider: provider, Title: provider, CWD: "/tmp", CreatedBy: "user", Meta: meta})
		if e != nil {
			t.Fatal(e)
		}
		var v map[string]any
		json.Unmarshal(row.Meta, &v)
		if v["project_id"] != p.ID {
			t.Fatal(v)
		}
	}
	rows, e := r.Sessions(ctx, p.ID, "one", 100)
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	member := rows[0]
	foreign := createCommon(t, r, "two")
	e = repo.ReplaceMetaKeys(ctx, member.ID, json.RawMessage(fmt.Sprintf(`{"project_id":%q}`, foreign.ID)))
	requireKind(t, e, core.Forbidden)
	if e = repo.ReplaceMetaKeys(ctx, member.ID, json.RawMessage(`{"project_id":null}`)); e != nil {
		t.Fatal(e)
	}
	rows, e = r.Sessions(ctx, p.ID, "one", 100)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
}
func TestSourceMetadataRejectsMissingWithoutOverwritingMembership(t *testing.T) {
	s, r := commonFixture(t)
	ctx := context.Background()
	p := createCommon(t, r, "one")
	repo := sessionsrepo.New(s)
	member, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "one", Kind: sessionmodel.Connection, Provider: "ssh", Title: "Supporting work", CWD: "/tmp", CreatedBy: "user", Meta: json.RawMessage(fmt.Sprintf(`{"project_id":%q,"keep":"yes"}`, p.ID))})
	if e != nil {
		t.Fatal(e)
	}
	e = repo.ReplaceMetaKeys(ctx, member.ID, json.RawMessage(`{"project_id":"missing"}`))
	requireKind(t, e, core.NotFound)
	got, e := repo.Get(ctx, member.ID)
	if e != nil {
		t.Fatal(e)
	}
	var meta map[string]any
	json.Unmarshal(got.Meta, &meta)
	if meta["project_id"] != p.ID {
		t.Fatal(meta)
	}
	rows, e := r.Sessions(ctx, p.ID, "one", 100)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	in := input()
	in.InstructionsMD = "Changed instructions"
	updated, e := r.Update(ctx, p.ID, in, p.ContextVersion)
	if e != nil {
		t.Fatal(e)
	}
	fresh, e := repo.ProjectContext(ctx, "one", member.Meta)
	if e != nil || fresh == nil || !strings.Contains(*fresh, "Changed instructions") || !strings.Contains(*fresh, fmt.Sprintf("Context version: %d", updated.ContextVersion)) {
		t.Fatal(fresh, e)
	}
}
func TestSourceOversizedCuratedContextRejectedBeforePersistence(t *testing.T) {
	_, r := commonFixture(t)
	in := input()
	in.GoalMD = strings.Repeat("g", 30000)
	in.InstructionsMD = strings.Repeat("i", 30000)
	in.MemoryMD = strings.Repeat("m", 30000)
	_, e := r.Create(context.Background(), "one", "user", in)
	requireKind(t, e, core.Invalid)
	rows, e := r.List(context.Background(), "one")
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestSourceProjectSessionPagingOwnerBeforeLimitRawCursorAndTieOrder(t *testing.T) {
	s, r := commonFixture(t)
	ctx := context.Background()
	p := createCommon(t, r, "one")
	for _, v := range [][2]string{{"a", "user"}, {"b", "user"}, {"c", "other"}, {"d", "other"}} {
		if _, e := s.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json)VALUES(?,'one','agent','codex','Worker','idle','/tmp',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',?)`, v[0], v[1], fmt.Sprintf(`{"project_id":%q}`, p.ID)); e != nil {
			t.Fatal(e)
		}
	}
	owner := "user"
	first, e := r.SessionPage(ctx, p.ID, "one", &owner, nil, 1)
	if e != nil || len(first.Items) != 1 || first.Items[0].ID != "b" {
		t.Fatal(first, e)
	}
	if first.Next == nil || first.Next.At != "2026-01-01T00:00:00Z" {
		t.Fatal(first.Next)
	}
	second, e := r.SessionPage(ctx, p.ID, "one", &owner, &projectsrepo.SessionCursor{At: "2026-01-01T00:00:00Z", ID: "b"}, 1)
	if e != nil || len(second.Items) != 1 || second.Items[0].ID != "a" {
		t.Fatal(second, e)
	}
	all, e := r.SessionPage(ctx, p.ID, "one", nil, nil, 10)
	if e != nil || len(all.Items) != 4 {
		t.Fatal(all, e)
	}
}
func TestCommonProjectsCASAndUTF8ByteLimits(t *testing.T) {
	_, r := commonFixture(t)
	p := createCommon(t, r, "one")
	start := make(chan struct{})
	done := make(chan error, 2)
	var workers sync.WaitGroup
	for i := 0; i < 2; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			_, e := r.Update(context.Background(), p.ID, input(), p.ContextVersion)
			done <- e
		}()
	}
	close(start)
	workers.Wait()
	close(done)
	count := 0
	for e := range done {
		if e == nil {
			count++
		} else {
			requireKind(t, e, core.Conflict)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	in := input()
	in.Name = strings.Repeat("界", 67)
	if _, e := r.Create(context.Background(), "one", "user", in); e == nil {
		t.Fatal("name byte limit ignored")
	}
	in = input()
	path := strings.Repeat("x", 2001)
	in.RepoPath = &path
	if _, e := r.Create(context.Background(), "one", "user", in); e == nil {
		t.Fatal("path byte limit ignored")
	}
}
