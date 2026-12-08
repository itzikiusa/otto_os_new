package designassist

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/access"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"testing"
)

func privateDesignEngine(t *testing.T, s *designhall.Service) *improve.Engine {
	t.Helper()
	home := t.TempDir()
	bus := s.Bus()
	if bus == nil {
		var e error
		bus, e = events.NewBus(128)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(bus.Close)
	}
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "absent-agent"), Home: home, Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: s.Store().Pool(), Events: bus, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(context.Background(), improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = engine.Close(context.Background()) })
	return engine
}
func TestContextActualStoryBrandRulesAndPrivateMemory(t *testing.T) {
	s := privateDesign(t)
	ctx := context.Background()
	pool := s.Store().Pool()
	root := t.TempDir()
	if _, e := pool.Writer.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','fixture','User',0,'2026-01-01T00:00:00Z');`); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W',?,'2026-01-01T00:00:00Z')`, root); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','u','viewer')`); e != nil {
		t.Fatal(e)
	}
	product := productrepo.New(pool)
	story, e := product.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "w", SourceKind: "jira", AccountID: "account", SourceKey: "PROJ-1", Title: "Linked story", URL: "https://fixture.invalid", Stage: "imported", TreeKind: "story", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = product.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: "Imported", BodyMD: "Acceptance: one clear CTA", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	brand := graphArtifact(t, s, "w", "Brand tokens", "<p>blue palette</p>")
	if _, e = s.Approve(ctx, brand.Artifact.ID, nil, designhall.UserAuthor("u")); e != nil {
		t.Fatal(e)
	}
	if _, e = s.CommitBytes(ctx, brand.Artifact, []byte("<p>unapproved red</p>"), designhall.SaveOptions{Kind: "autosave", Author: designhall.UserAuthor("u"), Validate: true, Provenance: json.RawMessage(`{}`), Change: "content"}); e != nil {
		t.Fatal(e)
	}
	project, e := s.Store().CreateProject(ctx, designhall.NewProject{WorkspaceID: "w", Name: "Project", BrandKitID: &brand.Artifact.ID, Meta: json.RawMessage(`{}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: "w", ProjectID: &project.ID, Format: "html", Title: "Hero", StoryID: &story.ID, Content: []byte("<p>Hero</p>"), Meta: json.RawMessage(`{}`), CreatedBy: "u", Author: designhall.UserAuthor("u"), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	engine := privateDesignEngine(t, s)
	path, e := engine.DesignSkillPath(ctx, "w")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte(improve.DesignSkillHeader()+improve.DesignRuleLine("a11y:contrast", "Keep contrast.")+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	memories, e := memory.New(pool)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(memories.Close)
	m := memory.DefaultNewMemory()
	m.Collection = "design"
	m.Scope = memory.Workspace
	m.Kind = "note"
	m.Body = "Keep CTA above fold"
	m.Title = "Shared"
	if _, e = memories.Save(ctx, "w", "u", []memory.NewMemory{m}); e != nil {
		t.Fatal(e)
	}
	m.Visibility = "private"
	m.Body = "Hidden private strategy"
	m.Title = "Hidden"
	if _, e = memories.Save(ctx, "w", "other", []memory.NewMemory{m}); e != nil {
		t.Fatal(e)
	}
	g, e := assembleGraph(ctx, s, access.NewRoleChecker(pool), identity.User{ID: "u"}, a.Artifact, nil, "bolder hero", nil, Refine)
	if e != nil {
		t.Fatal(e)
	}
	full, e := completeContext(ctx, s, product, engine, memories, g)
	if e != nil {
		t.Fatal(e)
	}
	b := RenderBrief(full.Brief)
	for _, v := range []string{"PROJ-1 Linked story", "Acceptance: one clear CTA", "blue palette", "a11y:contrast", "Keep contrast.", "Shared: Keep CTA above fold"} {
		if !strings.Contains(b, v) {
			t.Fatal(v, b)
		}
	}
	if strings.Contains(b, "unapproved red") || strings.Contains(b, "Hidden private strategy") {
		t.Fatal(b)
	}
	if len(full.Rules) != 1 || len(full.Brand) == 0 {
		t.Fatal(full)
	}
}
