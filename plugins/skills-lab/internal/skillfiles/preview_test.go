package skillfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewUsesTwoMiBFromTheSameHashStream(t *testing.T) {
	root := t.TempDir()
	prefix := bytes.Repeat([]byte{'a'}, 2*1024*1024-2)
	raw := append(append(prefix, []byte("\U0001f600")...), bytes.Repeat([]byte{0}, 2*1024*1024)...)
	const source = "fixture.md"
	if err := os.WriteFile(filepath.Join(root, source), raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPreview(context.Background(), root, source, source)
	want := string(prefix) + "\ufffd"
	if err != nil || got.Path != source || got.Content != want || got.Binary || got.Hash != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatalf("preview has path %q, %d bytes, binary %v, hash %q, error %v", got.Path, len(got.Content), got.Binary, got.Hash, err)
	}
	if got.Hash == fmt.Sprintf("%x", sha256.Sum256(raw[:2*1024*1024])) {
		t.Fatal("file hash incorrectly covers only the visible preview")
	}
}

func TestPreviewMatchesNativeBinaryAndOriginalPathRules(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	for _, tc := range []struct {
		name   string
		raw    []byte
		binary bool
	}{
		{" none.md ", nil, false},
		{"early.txt", append(append([]byte{255, 254}, bytes.Repeat([]byte{'x'}, 7997)...), 0), true},
		{"late.txt", append(bytes.Repeat([]byte{'x'}, 8000), 0), false},
	} {
		if err := os.WriteFile(filepath.Join(root, tc.name), tc.raw, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := ReadPreview(context.Background(), root, tc.name, tc.name)
		if err != nil || result.Path != tc.name || result.Binary != tc.binary || result.Hash != fmt.Sprintf("%x", sha256.Sum256(tc.raw)) {
			t.Fatalf("unexpected %q result: binary %v hash %q error %v", result.Path, result.Binary, result.Hash, err)
		}
		if tc.binary && !strings.HasPrefix(result.Content, "\ufffd\ufffd") {
			t.Fatalf("native lossy decoding lost invalid byte boundaries: %q", result.Content[:8])
		}
	}
	if err := os.WriteFile(filepath.Join(extra, "fixture.md"), []byte("other fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(extra, "fixture.md"), filepath.Join(root, "external.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPreview(context.Background(), root, "external.md", "external.md"); err == nil {
		t.Fatal("worker followed a link outside the authorized skill")
	}
	// Otto resolves a valid in-scope alias and still returns the requested path.
	result, err := ReadPreview(context.Background(), root, " none.md ", "alias.md")
	if err != nil || result.Path != "alias.md" || result.Content != "" {
		t.Fatalf("canonical target lost visible alias: %#v %v", result, err)
	}
	if _, err := ReadPreview(context.Background(), root, "late.txt", "../unsafe"); err == nil {
		t.Fatal("worker accepted an invalid requested library path")
	}
}
