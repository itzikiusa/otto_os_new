package product

import (
	"context"
	"os"
	"otto/internal/productrepo"
	"path/filepath"
	"testing"
)

func TestSourceConfinedJoinPreservesRawCapturedRootAndNormalizesOnlyRelative(t *testing.T) {
	root := t.TempDir() + "/alias/.."
	path, ok := confineDeletionJoin(root, "child/./leaf")
	if !ok || path != root+"/child/leaf" {
		t.Fatal("source root was cleaned", path, ok)
	}
}
func TestStoryDeleteRawCapturedRootDoesNotDeleteLexicalDecoy(t *testing.T) {
	o, _ := runtimeFixture(t)
	ctx := context.Background()
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Raw deletion root", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	base := t.TempDir()
	physical := filepath.Join(base, "physical")
	deep := filepath.Join(physical, "deep")
	if e = os.MkdirAll(deep, 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(base, "alias")
	if e = os.Symlink(deep, alias); e != nil {
		t.Fatal(e)
	}
	raw := alias + "/../attachments"
	owned := filepath.Join(physical, "attachments", s.ID)
	decoy := filepath.Join(base, "attachments", s.ID)
	for _, p := range []string{owned, decoy} {
		if e = os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(p, "sentinel"), []byte("private"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	d, e := NewStoryDeleter(DeletionOptions{Store: o.Store, Repository: o.Repository, WithoutSessions: true, AttachmentsRoot: raw})
	if e != nil {
		t.Fatal(e)
	}
	if e = d.Delete(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(owned); !os.IsNotExist(e) {
		t.Fatal("source physical target retained", e)
	}
	if b, e := os.ReadFile(filepath.Join(decoy, "sentinel")); e != nil || string(b) != "private" {
		t.Fatal("lexical decoy was changed", string(b), e)
	}
}
