package assistant

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHermesSourceParsingCapsAndReadOnlyScan(t *testing.T) {
	if got := ParseHermesEntries(" a\n§\n b § § c "); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatal(got)
	}
	long := ParseHermesEntries(strings.Repeat("א", 4001))
	if len(long) != 1 || len([]rune(long[0])) != 4000 {
		t.Fatal("unicode cap")
	}
	dir := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("MEMORY.md", "a§b")
	put("USER.md", "c")
	put("notes.txt", "ignored")
	put(".hidden.md", "hidden")
	put("bad.md", string([]byte{255}))
	if e := os.Symlink(filepath.Join(dir, "USER.md"), filepath.Join(dir, "LINK.md")); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	mods := map[string]int64{}
	for _, entry := range before {
		info, _ := os.Lstat(filepath.Join(dir, entry.Name()))
		mods[entry.Name()] = info.ModTime().UnixNano()
	}
	got := ScanHermesDir(dir)
	want := []HermesFile{{Name: "MEMORY.md", Entries: []string{"a", "b"}}, {Name: "USER.md", Entries: []string{"c"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	after, _ := os.ReadDir(dir)
	if len(after) != len(before) {
		t.Fatal("scan wrote entries")
	}
	for _, entry := range after {
		info, _ := os.Lstat(filepath.Join(dir, entry.Name()))
		if info.ModTime().UnixNano() != mods[entry.Name()] {
			t.Fatal("scan changed", entry.Name())
		}
	}
	if !reflect.DeepEqual(HermesTags("user.MD"), []string{"hermes", "profile"}) {
		t.Fatal("ASCII insensitive tag")
	}
	if len(ScanHermesDir(filepath.Join(dir, "missing"))) != 0 {
		t.Fatal("missing should empty")
	}
}
func TestHermesUserTriggeredImportUsesRealOwnerMemoryAndSourceFailureCounts(t *testing.T) {
	memories, _, _, owner := memoriesFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "USER.md")
	content := "known§new fact§" + strings.Repeat("א", 3000)
	if e := os.WriteFile(path, []byte(content), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := memories.Save(ctx, owner, MemorySave{Text: "known", SourceKind: "user"}); e != nil {
		t.Fatal(e)
	}
	preview := memories.HermesPreview(ctx, owner, &dir)
	if !preview.Available || len(preview.Entries) != 3 || !preview.Entries[0].Duplicate || preview.Entries[1].Duplicate {
		t.Fatal(preview)
	}
	result := memories.ImportHermes(ctx, owner, &dir)
	if result.Queued != 1 || result.Duplicates != 1 || !reflect.DeepEqual(result.Files, []string{"USER.md"}) {
		t.Fatal("oversized entry skipped rather than false queued", result)
	}
	accepted, pending, e := memories.List(ctx, owner, nil, 500)
	if e != nil || len(accepted) != 1 || len(pending) != 1 || pending[0].SourceKind != "hermes" {
		t.Fatal(accepted, pending, e)
	}
	again := memories.ImportHermes(ctx, owner, &dir)
	if again.Queued != 0 || again.Duplicates != 2 {
		t.Fatal(again)
	}
	after, e := os.ReadFile(path)
	if e != nil || string(after) != content {
		t.Fatal("import mutated source", e)
	}
}
