package hostfold

import (
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
)

func TestImagesUseRawDataDirectoryPrefix(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	child := filepath.Join(actual, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	store := ImageStore(link+"/..", transcript.ProviderClaude, "sid.jsonl")
	id := store.Put("image/png", "aGVsbG8=")
	path := filepath.Join(actual, "transcripts", "sid", "img", id+".png")
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "hello" {
		t.Fatalf("image physical placement %q %v", raw, err)
	}
	p, _, ok := store.Find(id)
	if !ok {
		t.Fatal("image unavailable")
	}
	raw, err = os.ReadFile(p)
	if err != nil || string(raw) != "hello" {
		t.Fatal(string(raw), err)
	}
}
