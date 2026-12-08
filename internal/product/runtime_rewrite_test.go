package product

import (
	"context"
	"os"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func runtimeFixture(t *testing.T) (AgentHostOptions, *Runtime) {
	t.Helper()
	o, h, home := agentHostFixture(t)
	_, e := o.Store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','x','Owner',0,'2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewService(o.Repository, issues.NewRepository(o.Store), secrets.NewFileStore(t.TempDir()))
	if e != nil {
		t.Fatal(e)
	}
	r, e := NewRuntime(RuntimeOptions{Service: s, Host: h, Library: contextengine.NewLibrary(t.TempDir()), Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return o, r
}
func TestRuntimeRewritePersistsActualSuggestedVersionStageEventAndBus(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Original", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	raw := `{"title":"Changed","body_markdown":"New body","change_notes":"Scope clarified"}`
	r.persistRewriteResult(ctx, "ws", story, "rfc-writer", LensRunResult{Raw: &raw})
	v, e := o.Repository.LatestVersionOfKind(ctx, story.ID, "suggested")
	if e != nil || v == nil || v.Title != "Changed" || v.BodyMD != "New body" || v.CreatedBy != "owner" || v.ChangeNotes == nil || *v.ChangeNotes != "Scope clarified" {
		t.Fatalf("version %#+v %v", v, e)
	}
	current, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || current.Stage != "refined" || current.Title != "Original" {
		t.Fatalf("source stage/title %#+v %v", current, e)
	}
	rows, e := o.Repository.ListEvents(ctx, story.ID, ptr("rewrite"))
	if e != nil || len(rows) != 1 || rows[0].Kind != "rewrite_suggested" || rows[0].Summary != "Rewrite suggested using skill 'rfc-writer'; change_notes: Scope clarified" {
		t.Fatalf("event %#+v %v", rows, e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.(events.ProductChanged).Status != "done" {
		t.Fatalf("notification %#+v %v", ev, e)
	}
}
func TestRuntimeRewriteFailureAndIndependentWriteErrorPreserveSourceOrdering(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	raw := "ébad"
	r.persistRewriteResult(ctx, "ws", story, "rfc-writer", LensRunResult{Raw: &raw})
	rows, e := o.Repository.ListEvents(ctx, story.ID, ptr("rewrite"))
	if e != nil || len(rows) != 1 || rows[0].Summary != "rewrite agent returned unparseable output (len=5)" {
		t.Fatalf("source byte length %#+v %v", rows, e)
	}
	r.persistRewriteResult(ctx, "ws", story, "rfc-writer", LensRunResult{Errored: true})
	rows, e = o.Repository.ListEvents(ctx, story.ID, ptr("rewrite"))
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	found := false
	for _, ev := range rows {
		if ev.Summary == "rewrite agent session failed (timeout/exit/start failure)" {
			found = true
		}
	}
	if !found {
		t.Fatal("source failure reason absent")
	}
	if _, e := o.Store.Writer.Exec(`CREATE TRIGGER reject_suggested BEFORE INSERT ON product_story_versions WHEN NEW.kind='suggested' BEGIN SELECT RAISE(ABORT,'owned source insert failure'); END`); e != nil {
		t.Fatal(e)
	}
	raw = `{"title":"X","body_markdown":"b","change_notes":"n"}`
	r.persistRewriteResult(ctx, "ws", story, "rfc-writer", LensRunResult{Raw: &raw})
	current, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || current.Stage != "refined" {
		t.Fatal("source independent stage write suppressed", e)
	}
	v, e := o.Repository.LatestVersionOfKind(ctx, story.ID, "suggested")
	if e != nil || v != nil {
		t.Fatal("failed version unexpectedly persisted", e)
	}
}
func TestRuntimeSourceContextAndSkillFallbackAreConcrete(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if body := r.skillBody("rfc-writer"); !strings.Contains(body, "---") {
		t.Fatal("bundled actual skill absent")
	}
	path, ok := r.options.Library.SkillPath("rfc-writer")
	if !ok {
		t.Fatal("library name refused")
	}
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte("---\ndescription: private override\n---\n\nActual private writer body"), 0600); e != nil {
		t.Fatal(e)
	}
	if body := r.skillBody("rfc-writer"); body != "---\ndescription: private override\n---\n\nActual private writer body" {
		t.Fatalf("library must precede bundled skill: %q", body)
	}
	md := r.storyContextMD(ctx, story.ID, story.Title, nil)
	if !strings.Contains(md, "T") {
		t.Fatal("actual story context missing")
	}
	md = r.storyContextMD(ctx, "missing", "Fallback", nil)
	if md != "# Fallback\n\n## Story\n\n\n" {
		t.Fatalf("source fallback %q", md)
	}
	if e := r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e := r.RunRewrite(ctx, RewriteRequest{}); e == nil {
		t.Fatal("closed runtime admitted rewrite")
	}
}

func TestRuntimeRejectsForeignCapturedTrustHome(t *testing.T) {
	_, r := runtimeFixture(t)
	bad := r.options
	bad.Home = t.TempDir()
	if other, e := NewRuntime(bad); e == nil {
		other.Close(context.Background())
		t.Fatal("foreign trust home accepted")
	}
	bad = r.options
	bad.Home = r.options.Home + "/"
	if other, e := NewRuntime(bad); e == nil {
		other.Close(context.Background())
		t.Fatal("normalized alias accepted instead of exact captured home")
	}
}
