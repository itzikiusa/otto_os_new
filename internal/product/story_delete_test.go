package product

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/productrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"testing"
)

func TestStoryDeleteSignalsActualRuntimeAndCleansOnlyConfinedSourceFiles(t *testing.T) {
	o, runtime := runtimeFixture(t)
	ctx := context.Background()
	repo := o.Repository
	if _, e := o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','Owned deletion',?,'2026-10-01T00:00:00Z')`, t.TempDir()); e != nil {
		t.Fatal(e)
	}
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Delete owned", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	sessions := sessionsrepo.New(o.Store)
	makeSession := func(meta any) string {
		b, _ := json.Marshal(meta)
		s, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "ws", Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), CreatedBy: "owner", Meta: b})
		if e != nil {
			t.Fatal(e)
		}
		return s.ID
	}
	work := makeSession(map[string]any{"work": map[string]string{"story_id": story.ID}})
	legacy := makeSession(map[string]string{"story_id": story.ID})
	unrelated := makeSession(map[string]string{"story_id": "other"})
	analysis, e := repo.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := repo.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: analysis.ID, Status: "running", SessionID: &work})
	if e != nil {
		t.Fatal(e)
	}
	settled, e := repo.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: analysis.ID, Status: "done"})
	if e != nil {
		t.Fatal(e)
	}
	activeFlag := runtime.options.Host.AgentCancels().Register(agent.ID)
	defer activeFlag.Close()
	settledFlag := runtime.options.Host.AgentCancels().Register(settled.ID)
	defer settledFlag.Close()
	storyFlag := runtime.options.Host.AgentCancels().Register(StoryRunCancelKey(story.ID))
	defer storyFlag.Close()
	foreignFlag := runtime.options.Host.AgentCancels().Register(StoryRunCancelKey("other"))
	defer foreignFlag.Close()
	attachment, e := repo.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: "ws", Filename: "file", Mime: "text/plain", StoragePath: "ignored-source-storage-path", Kind: "mockup", Source: "user", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	attachments, scratch := filepath.Join(root, "attachments"), filepath.Join(root, "scratch")
	owned, scratchOwned := filepath.Join(attachments, story.ID), filepath.Join(scratch, attachment.ID)
	for _, dir := range []string{owned, scratchOwned, filepath.Join(attachments, "other")} {
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "sentinel"), []byte("private"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	deletion, e := NewStoryDeleter(DeletionOptions{Store: o.Store, Repository: repo, Runtime: runtime, Attachments: repo, AttachmentsRoot: attachments, MockupScratchRoot: scratch})
	if e != nil {
		t.Fatal(e)
	}
	if e = deletion.Delete(ctx, story.ID); e != nil {
		t.Fatal(e)
	}
	if !activeFlag.IsCancelled() || settledFlag.IsCancelled() || !storyFlag.IsCancelled() || foreignFlag.IsCancelled() {
		t.Fatal("source cancellation scope changed")
	}
	for _, id := range []string{work, legacy} {
		row, e := sessions.Get(ctx, id)
		if e != nil || row.Status != sessionmodel.Exited {
			t.Fatal(row, e)
		}
	}
	other, e := sessions.Get(ctx, unrelated)
	if e != nil || other.Status != sessionmodel.Running {
		t.Fatal(other, e)
	}
	if _, e = repo.GetStory(ctx, story.ID); e == nil {
		t.Fatal("story survived")
	}
	if _, e = os.Stat(owned); !os.IsNotExist(e) {
		t.Fatal("owned attachment dir survived", e)
	}
	if _, e = os.Stat(scratchOwned); !os.IsNotExist(e) {
		t.Fatal("owned scratch survived", e)
	}
	if _, e = os.Stat(filepath.Join(attachments, "other", "sentinel")); e != nil {
		t.Fatal("unrelated file touched", e)
	}
}
func TestStoryDeleteAttachmentReadFailureStillDeletesRowsAndKeepsUnknownScratch(t *testing.T) {
	o, runtime := runtimeFixture(t)
	ctx := context.Background()
	repo := o.Repository
	if _, e := o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','Owned deletion',?,'2026-10-01T00:00:00Z')`, t.TempDir()); e != nil {
		t.Fatal(e)
	}
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Bad attachment date", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	att, e := repo.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: "ws", Filename: "file", Mime: "text/plain", Kind: "mockup", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	scratch := t.TempDir()
	owned := filepath.Join(scratch, att.ID)
	if e = os.Mkdir(owned, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`UPDATE product_attachments SET created_at='invalid' WHERE id=?`, att.ID); e != nil {
		t.Fatal(e)
	}
	deletion, e := NewStoryDeleter(DeletionOptions{Store: o.Store, Repository: repo, Runtime: runtime, Attachments: repo, MockupScratchRoot: scratch})
	if e != nil {
		t.Fatal(e)
	}
	if e = deletion.Delete(ctx, story.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.GetStory(ctx, story.ID); e == nil {
		t.Fatal("row deletion incorrectly suppressed")
	}
	if _, e = os.Stat(owned); e != nil {
		t.Fatal("unknown scratch cleaned despite source list failure", e)
	}
}
func TestStoryDeleteConfinesSourceComponentsAndRejectsForeignAuthorities(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"../escape", "x/../../escape", "/absolute", "bad\x00name", string([]byte{255})} {
		if _, ok := confineDeletionJoin(root, name); ok {
			t.Fatalf("accepted %q", name)
		}
	}
	for _, name := range []string{"minted-id", "nested/./id", `back\slash`} {
		path, ok := confineDeletionJoin(root, name)
		if !ok || path != filepath.Join(root, name) {
			t.Fatal(path, ok)
		}
	}
	o, runtime := runtimeFixture(t)
	for _, change := range []func(*DeletionOptions){func(o *DeletionOptions) { o.Runtime = nil }, func(o *DeletionOptions) { o.WithoutSessions = true }, func(o *DeletionOptions) { o.Attachments = productrepo.New(o.Store) }, func(o *DeletionOptions) { o.AttachmentsRoot = "relative" }, func(o *DeletionOptions) { o.Repository = productrepo.New(o.Store) }} {
		option := DeletionOptions{Store: o.Store, Repository: o.Repository, Runtime: runtime}
		change(&option)
		if d, e := NewStoryDeleter(option); e == nil || d != nil {
			t.Fatal("foreign or implicit ownership admitted", e)
		}
	}
}
