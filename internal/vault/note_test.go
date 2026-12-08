package vault

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceNoteMetadataDescribesExactResponseAndResolvesLinks(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	note, e := eng.Note(ctx, "w", v.ID, "services/auth-api.md")
	if e != nil || note.Meta.OKFType == nil || *note.Meta.OKFType != "Service" || !reflect.DeepEqual(note.Meta.Tags, []string{"auth", "security", "jwt"}) || !reflect.DeepEqual(note.Meta.Aliases, []string{"The Auth Service"}) {
		t.Fatal(note, e)
	}
	for _, l := range note.Outgoing {
		if l.Kind == "embed" && (l.DstPath == nil || *l.DstPath != "assets/arch.png") {
			t.Fatal(l)
		}
	}
	body := "# External\n[[auth-api]]\n"
	if e = os.WriteFile(filepath.Join(root, "new.md"), []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	note, e = eng.Note(ctx, "other", v.ID, "new.md")
	if e != nil || note.Raw != body || note.Meta.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) || note.Meta.Title != "External" || len(note.Outgoing) != 1 || note.Outgoing[0].DstPath == nil || *note.Outgoing[0].DstPath != "services/auth-api.md" {
		t.Fatal(note, e)
	}
	large := strings.Repeat("x", MaxFTSBytes+1)
	if e = os.WriteFile(filepath.Join(root, "large.md"), []byte(large), 0600); e != nil {
		t.Fatal(e)
	}
	note, e = eng.Note(ctx, "w", v.ID, "large.md")
	if e != nil || note.Raw != large || note.Meta.Size != int64(len(large)) || note.Meta.ContentIndexStatus != ContentSizeLimited || note.Meta.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(large))) {
		t.Fatal(note.Meta, e)
	}
	if e = os.WriteFile(filepath.Join(root, "bad.md"), []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Note(ctx, "w", v.ID, "bad.md"); e == nil || !strings.Contains(e.Error(), "note is not UTF-8") {
		t.Fatal(e)
	}
}
func TestSourceAssetsAndNoteSymlinksUseDifferentSourceGuards(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if e = os.WriteFile(outside, []byte("owned private outside"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(root, "out.md")); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Note(ctx, "w", v.ID, "out.md"); e == nil || !strings.Contains(e.Error(), "target must not be a symlink") {
		t.Fatal(e)
	}
	if _, e = eng.AssetPath(ctx, "w", v.ID, "out.md"); e == nil || !strings.Contains(e.Error(), "path escapes the vault") {
		t.Fatal(e)
	}
	if e = os.Symlink("assets/arch.png", filepath.Join(root, "inside.png")); e != nil {
		t.Fatal(e)
	}
	asset, e := eng.AssetPath(ctx, "w", v.ID, "inside.png")
	expected, e2 := canonical(filepath.Join(root, "assets/arch.png"))
	if e != nil || e2 != nil || asset != expected {
		t.Fatal(asset, e, expected, e2)
	}
	if e = os.WriteFile(filepath.Join(root, "private.PEM"), []byte("privatefixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.AssetPath(ctx, "w", v.ID, "private.PEM"); e == nil || !strings.Contains(e.Error(), "path holds credentials") {
		t.Fatal(e)
	}
}
