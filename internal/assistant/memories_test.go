package assistant

import (
	"context"
	"errors"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/memory"
	"otto/internal/workspaces"
	"testing"
)

func memoriesFixture(t *testing.T) (*Memories, *Threads, *memory.Service, string) {
	t.Helper()
	threads, _, store, owner, _ := threadsFixture(t)
	if _, e := workspaces.New(store).EnsureScratch(context.Background(), t.TempDir()); e != nil {
		t.Fatal(e)
	}
	facts, e := memory.New(store)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(facts.Close)
	m, e := NewMemories(facts, threads)
	if e != nil {
		t.Fatal(e)
	}
	return m, threads, facts, owner
}
func TestAssistantMemoryOwnerPartitionDuplicateAndReactivationReview(t *testing.T) {
	m, _, facts, owner := memoriesFixture(t)
	ctx := context.Background()
	saved, e := m.Save(ctx, owner, MemorySave{Text: "Prefers short summaries", SourceKind: "user"})
	if e != nil || saved.Collection != "assistant" || saved.Visibility != "private" || saved.StoryID == nil || *saved.StoryID != StoryOf(owner) {
		t.Fatal(saved, e)
	}
	existing, e := m.Save(ctx, owner, MemorySave{Text: "Prefers short summaries", SourceKind: "agent", Pending: true})
	if e != nil || existing.ID != saved.ID || existing.State != "accepted" {
		t.Fatal("accepted duplicate demoted", existing, e)
	}
	_, e = m.GetOwned(ctx, "other", saved.ID)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal(e)
	}
	token, e := m.ForgetOne(ctx, owner, saved.ID)
	if e != nil || token == "" {
		t.Fatal(e)
	}
	reactivated, e := m.Save(ctx, owner, MemorySave{Text: "Prefers short summaries", SourceKind: "agent", Pending: true})
	if e != nil || reactivated.ID != saved.ID || reactivated.State != "suggested" {
		t.Fatal("source precheck excludes forgotten row", reactivated, e)
	}
	rows, e := facts.List(ctx, "scratch", memory.ListFilter{Viewer: &owner})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	other, e := m.Save(ctx, "other", MemorySave{Text: "Prefers short summaries", SourceKind: "user"})
	if e != nil || other.ID == saved.ID {
		t.Fatal("cross-owner dedupe", other, e)
	}
	accepted, pending, e := m.List(ctx, owner, nil, 500)
	if e != nil || len(accepted) != 0 || len(pending) != 1 || pending[0].ID != saved.ID {
		t.Fatal(accepted, pending, e)
	}
}
func TestAssistantRememberChipAndAllSourceReviewItemsSettle(t *testing.T) {
	m, threads, _, owner := memoriesFixture(t)
	ctx := context.Background()
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	settings := DefaultRoutingSettings()
	settings.MemoryApproval = true
	if e = threads.SaveSettings(ctx, owner, settings); e != nil {
		t.Fatal(e)
	}
	a, pending, e := m.RememberFromAgent(ctx, owner, &thread.ID, "keep this fact", nil, []string{"one"})
	if e != nil || !pending {
		t.Fatal(a, pending, e)
	}
	again, pending, e := m.RememberFromAgent(ctx, owner, &thread.ID, "keep this fact", nil, nil)
	if e != nil || !pending || again.ID != a.ID {
		t.Fatal(again, pending, e)
	}
	tasks, e := threads.repo.NeedsYou(ctx, owner)
	if e != nil || len(tasks) != 2 {
		t.Fatal("source creates review for each pending remember", tasks, e)
	}
	accepted, e := m.Accept(ctx, owner, a.ID)
	if e != nil || accepted.State != "accepted" {
		t.Fatal(accepted, e)
	}
	tasks, e = threads.repo.NeedsYou(ctx, owner)
	if e != nil || len(tasks) != 0 {
		t.Fatal("reviews not all settled", tasks, e)
	}
	turns, e := threads.repo.ListTurns(ctx, thread.ID, nil, 20)
	if e != nil || len(turns) != 2 || turns[0].Kind != "memory" {
		t.Fatal(turns, e)
	}
}
func TestAssistantForgetSearchUndoAndWireSource(t *testing.T) {
	m, _, _, owner := memoriesFixture(t)
	ctx := context.Background()
	row, e := m.Save(ctx, owner, MemorySave{Text: "Dana owns billing", SourceKind: "hermes", SourceRef: stringPointer("notes.md")})
	if e != nil {
		t.Fatal(e)
	}
	wire := MemoryToWire(row)
	if wire.Source.Kind != "hermes" || wire.Source.File == nil || *wire.Source.File != "notes.md" || wire.Source.ThreadID != nil {
		t.Fatal(wire)
	}
	gone, tokens, e := m.ForgetMatching(ctx, owner, "billing")
	if e != nil || len(gone) != 1 || len(tokens) != 1 || gone[0].ID != row.ID {
		t.Fatal(gone, e)
	}
	restored, e := m.Undo(ctx, owner, tokens[0])
	if e != nil || !restored.Active || restored.ID != row.ID {
		t.Fatal(restored, e)
	}
	if _, e = m.Undo(ctx, owner, tokens[0]); e == nil {
		t.Fatal("token replay")
	}
	token, e := m.ForgetOne(ctx, owner, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = m.Undo(ctx, "other", token)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal("source restores by secret then withholds other owner row", e)
	}
	restored, e = m.GetOwned(ctx, owner, row.ID)
	if e != nil || !restored.Active {
		t.Fatal("source token restore occurs before owner response check", restored, e)
	}
}
