package memory

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"testing"
)

func memoryFixture(t *testing.T) (*Service, *state.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := featureTemplate.Clone(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	_, err = store.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','memory','/private','now'),('other','other','/private','now')`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, store
}
func TestSourceMemorySaveExactDedupReactivationAndPrivateIsolation(t *testing.T) {
	s, store := memoryFixture(t)
	ctx := context.Background()
	input := NewMemory{Collection: "findings", RecordType: "note", Scope: Workspace, Kind: "finding", Title: "SQLi", Body: " A  finding\nwith EVIDENCE ", SourceKind: "analysis", Visibility: "shared", Tags: []string{"security"}, Refs: []MemoryRef{{Kind: "commit", Ref: "abc"}}}
	first, err := s.SaveDetailed(ctx, "ws", "alice", []NewMemory{input})
	if err != nil || len(first) != 1 || first[0].Outcome != Created || !first[0].Memory.Active {
		t.Fatal(first, err)
	}
	original := first[0].Memory
	input.Title = "must not replace title"
	input.Body = "a finding with evidence"
	dup, err := s.SaveDetailed(ctx, "ws", "bob", []NewMemory{input})
	if err != nil || dup[0].Outcome != Existing || dup[0].Memory.ID != original.ID || dup[0].Memory.Title != "SQLi" || dup[0].Memory.CreatedBy != "alice" {
		t.Fatal(dup, err)
	}
	_, err = store.Writer.ExecContext(ctx, `UPDATE memories SET active=0,forgotten_at=1,undo_token='secret',state='contradicted',superseded_by='x' WHERE id=?`, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	revived, err := s.SaveDetailed(ctx, "ws", "alice", []NewMemory{input})
	if err != nil || revived[0].Outcome != Reactivated || revived[0].Memory.Version != 2 || revived[0].Memory.ForgottenAt != nil || revived[0].Memory.UndoToken != nil || revived[0].Memory.State != "accepted" || revived[0].Memory.SupersededBy != nil {
		t.Fatal(revived, err)
	}
	input.Visibility = "private"
	_, err = s.Save(ctx, "ws", "alice", []NewMemory{input})
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal("scope changed by dedup", err)
	}
	input.Body = "another private finding"
	saved, err := s.Save(ctx, "ws", "alice", []NewMemory{input})
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	_, err = s.Save(ctx, "ws", "bob", []NewMemory{input})
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal("private duplicate disclosed", err)
	}
	if _, err = s.GetVisible(ctx, "ws", saved[0].ID, ptr("bob")); !errors.As(err, &problem) || problem.Kind != core.NotFound {
		t.Fatal("other private row visible", err)
	}
	if _, err = s.Get(ctx, "other", saved[0].ID); !errors.As(err, &problem) || problem.Kind != core.NotFound {
		t.Fatal("cross workspace read", err)
	}
	input.Visibility = "public"
	if _, err = s.Save(ctx, "ws", "alice", []NewMemory{input}); !errors.As(err, &problem) || problem.Kind != core.Invalid {
		t.Fatal("invalid visibility", err)
	}
}
func TestSourceMemoryContentHashUsesWhitespaceAndFullUnicodeLower(t *testing.T) {
	if ContentHash(" A\nB ") != ContentHash("a b") {
		t.Fatal("normalization")
	}
	if ContentHash("İ") != ContentHash("i\u0307") {
		t.Fatal("full unicode lowercase")
	}
}
func ptr(s string) *string { return &s }
