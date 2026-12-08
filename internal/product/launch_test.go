package product

import (
	"context"
	"encoding/json"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/settings"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func privateLauncher(t *testing.T) (AgentHostOptions, *Runtime, *Launcher, workspaces.Workspace, productrepo.ProductStory) {
	t.Helper()
	o, r := runtimeFixture(t)
	ctx := context.Background()
	ws, e := workspaces.New(o.Store).Create(ctx, "Source launches", t.TempDir(), "owner")
	if e != nil {
		t.Fatal(e)
	}
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: ws.ID, SourceKind: "draft", Title: "Source", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false}, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	t.Cleanup(func() { engine.Close() })
	budgets, e := budget.New(o.Store, engine)
	if e != nil {
		t.Fatal(e)
	}
	l, e := NewLauncher(LauncherOptions{Store: o.Store, Service: r.options.Service, Runtime: r, Budgets: budgets, Home: r.options.Home, TempDir: r.options.TempDir})
	if e != nil {
		t.Fatal(e)
	}
	return o, r, l, ws, story
}
func TestProductLaunchSourceRolesStoryAndBudgetBeforeProvider(t *testing.T) {
	o, _, l, ws, story := privateLauncher(t)
	ctx := context.Background()
	actor := identity.User{ID: "owner"}
	other := identity.User{ID: "stranger"}
	if e := l.Rewrite(ctx, other, ws.ID, story.ID, RewriteLaunchRequest{}); e == nil || !strings.Contains(e.Error(), "not a member") {
		t.Fatal(e)
	}
	if _, e := o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('other','other','/private','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	if _, e := o.Store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('other','owner','editor')`); e != nil {
		t.Fatal(e)
	}
	if e := l.Rewrite(ctx, actor, "other", story.ID, RewriteLaunchRequest{}); e == nil || !strings.Contains(e.Error(), "story not found in workspace") {
		t.Fatal(e)
	}
	if e := settings.New(o.Store).Put(ctx, budget.SettingsKey, json.RawMessage(`{"enforce":"invalid"}`)); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		run   func() error
		label string
	}{{func() error { return l.Rewrite(ctx, actor, ws.ID, story.ID, RewriteLaunchRequest{}) }, "rewrite"}, {func() error { return l.GenerateTests(ctx, actor, ws.ID, story.ID, RewriteLaunchRequest{}) }, "test generation"}, {func() error { return l.GeneratePlan(ctx, actor, ws.ID, story.ID, PlanLaunchRequest{}) }, "plan generation"}, {func() error { _, e := l.Analyze(ctx, actor, ws.ID, story.ID, AnalyzeLaunchRequest{}); return e }, "analysis"}} {
		if e := c.run(); e == nil || !strings.Contains(e.Error(), "Budget exceeded — "+c.label+" blocked:") {
			t.Errorf("%s: %v", c.label, e)
		}
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("refused launcher spawned provider")
	}
	rows, e := o.Repository.ListAnalyses(ctx, story.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestProductLaunchSourceCWDAndAnalysisCollision(t *testing.T) {
	o, _, l, ws, story := privateLauncher(t)
	ctx := context.Background()
	actor := identity.User{ID: "owner"}
	if e := l.Rewrite(ctx, actor, ws.ID, story.ID, RewriteLaunchRequest{CWD: ptr("/")}); e == nil || !strings.Contains(e.Error(), "filesystem root") {
		t.Fatal(e)
	}
	if _, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	if _, e := l.Analyze(ctx, actor, ws.ID, story.ID, AnalyzeLaunchRequest{}); e == nil || !strings.Contains(e.Error(), "already running") {
		t.Fatal(e)
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("collision spawned provider")
	}
}
