package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func sourceVaultInput(body string) NewMemory {
	return NewMemory{Collection: "product", RecordType: "item", Visibility: "shared", Scope: Workspace, Kind: "fact", Title: "Settlement window", Body: body, Entities: []string{}, Tags: []string{"payments", "ops"}, SourceKind: "manual", Refs: []MemoryRef{}}
}
func sourceVaultService(t *testing.T, root string) *Service {
	t.Helper()
	_, store := memoryFixture(t)
	s, e := NewWithVault(store, root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s
}
func vaultSourceAssert(t *testing.T, ok bool, label string) {
	t.Helper()
	if !ok {
		t.Fatal(label)
	}
}
func sourceVaultEntries(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	entries, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	return entries
}
func sourceVaultRead(t *testing.T, p string) string {
	t.Helper()
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestSourceVaultFailedExportReportedAndIdenticalRetryRepairs(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "mirror")
	if e := os.WriteFile(root, []byte("not a directory"), 0600); e != nil {
		t.Fatal(e)
	}
	s := sourceVaultService(t, root)
	_, e := s.Save(ctx, "ws", "alice", []NewMemory{sourceVaultInput("retry export body")})
	vaultSourceAssert(t, e != nil, "mirror failure must be visible")
	if e = os.Remove(root); e != nil {
		t.Fatal(e)
	}
	saved, e := s.Save(ctx, "ws", "alice", []NewMemory{sourceVaultInput("retry export body")})
	if e != nil {
		t.Fatal(e)
	}
	files := sourceVaultEntries(t, filepath.Join(root, "ws"))
	vaultSourceAssert(t, len(files) == 1, "one note")
	p := filepath.Join(root, "ws", files[0].Name())
	vaultSourceAssert(t, strings.Contains(sourceVaultRead(t, p), "retry export body"), "body retained")
	if e = os.WriteFile(p, []byte("user edit"), 0600); e != nil {
		t.Fatal(e)
	}
	again, e := s.Save(ctx, "ws", "alice", []NewMemory{sourceVaultInput("retry export body")})
	if e != nil {
		t.Fatal(e)
	}
	vaultSourceAssert(t, again[0].ID == saved[0].ID, "same id")
	vaultSourceAssert(t, sourceVaultRead(t, p) == "user edit", "preserve user edit")
}
func TestSourceVaultConcurrentDuplicateExportsPublishOneCompleteNote(t *testing.T) {
	root := t.TempDir()
	s := sourceVaultService(t, root)
	body := strings.Repeat("concurrent export body ", 10000)
	var a, b []Memory
	var ea, eb error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		a, ea = s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput(body)})
	}()
	go func() {
		defer wg.Done()
		b, eb = s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput(body)})
	}()
	wg.Wait()
	if ea != nil || eb != nil {
		t.Fatal(ea, eb)
	}
	vaultSourceAssert(t, a[0].ID == b[0].ID, "dedup same id")
	files := sourceVaultEntries(t, filepath.Join(root, "ws"))
	vaultSourceAssert(t, len(files) == 1, "no orphan temp or duplicate note")
	vaultSourceAssert(t, sourceVaultRead(t, filepath.Join(root, "ws", files[0].Name())) == ToMarkdown(&a[0], nil), "complete exact note")
}
func TestSourceVaultExportRetryRefusesNonFileDestination(t *testing.T) {
	root := t.TempDir()
	s := sourceVaultService(t, root)
	saved, e := s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput("export collision")})
	if e != nil {
		t.Fatal(e)
	}
	p := NewVaultWriter(root).NotePath("ws", &saved[0])
	if e = os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(p, 0700); e != nil {
		t.Fatal(e)
	}
	_, e = s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput("export collision")})
	vaultSourceAssert(t, e != nil, "retry must refuse directory")
	info, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	vaultSourceAssert(t, info.IsDir(), "directory retained")
}
func TestSourceVaultSaveWritesAnObsidianNote(t *testing.T) {
	root := t.TempDir()
	s := sourceVaultService(t, root)
	saved, e := s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput("settlement runs nightly at 02:00 UTC")})
	if e != nil {
		t.Fatal(e)
	}
	files := sourceVaultEntries(t, filepath.Join(root, "ws"))
	vaultSourceAssert(t, len(files) == 1, "one note written")
	content := sourceVaultRead(t, filepath.Join(root, "ws", files[0].Name()))
	vaultSourceAssert(t, strings.HasPrefix(content, "---\n"), "YAML frontmatter")
	vaultSourceAssert(t, strings.Contains(content, "id: "+saved[0].ID), "id")
	vaultSourceAssert(t, strings.Contains(content, "visibility: shared"), "shared visibility")
	vaultSourceAssert(t, strings.Contains(content, "tags: [payments, ops]"), "tags")
	vaultSourceAssert(t, strings.Contains(content, "settlement runs nightly"), "body")
}
func TestSourceVaultMarkdownRoundTrips(t *testing.T) {
	body := "deposits over 10000 trigger enhanced KYC"
	note := "---\nid: x1\nkind: constraint\ncollection: product\nscope: story\nsource_kind: analysis\nvisibility: private\ntags: [kyc, compliance]\ntitle: KYC threshold\n---\n\n[[Compliance]] [[KYC]]\n\n" + body + "\n"
	n := ParseToNew(note)
	if n == nil {
		t.Fatal("parse")
	}
	vaultSourceAssert(t, n.Kind == "constraint", "kind")
	vaultSourceAssert(t, n.Collection == "product", "collection")
	vaultSourceAssert(t, n.Visibility == "private", "visibility")
	vaultSourceAssert(t, n.Scope == Story, "scope")
	vaultSourceAssert(t, len(n.Tags) == 2 && n.Tags[0] == "kyc" && n.Tags[1] == "compliance", "tags")
	vaultSourceAssert(t, strings.Contains(n.Body, "enhanced KYC"), "body")
	vaultSourceAssert(t, !strings.Contains(n.Body, "[["), "wikilink stripped")
}
func TestSourceVaultReindexSharedVaultMakesItSearchable(t *testing.T) {
	s, _ := memoryFixture(t)
	saved, e := s.Save(context.Background(), "ws", "alice", []NewMemory{sourceVaultInput("a temporary in-db note")})
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	if e = os.WriteFile(filepath.Join(dir, "a.md"), []byte(ToMarkdown(&saved[0], nil)), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "b.md"), []byte("---\nid: ext1\nkind: decision\ncollection: product\nscope: workspace\nsource_kind: manual\nvisibility: shared\ntags: []\ntitle: Webhook choice\n---\n\nuse webhooks not polling for settlement\n"), 0600); e != nil {
		t.Fatal(e)
	}
	fresh, _ := memoryFixture(t)
	n, e := fresh.ReindexVault(context.Background(), "ws", "alice", dir)
	if e != nil {
		t.Fatal(e)
	}
	vaultSourceAssert(t, n >= 2, "re-indexed both notes")
	text := "webhooks settlement polling"
	hits, e := fresh.Search(context.Background(), "ws", MemoryQuery{Text: &text, Mode: Hybrid, K: 5})
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, h := range hits {
		found = found || strings.Contains(h.Memory.Body, "use webhooks")
	}
	vaultSourceAssert(t, found, "re-indexed shared note searchable")
}
func TestSourceVaultAutomaticExportOmitsPrivateMemories(t *testing.T) {
	root := t.TempDir()
	s := sourceVaultService(t, root)
	private := sourceVaultInput("creator-only fixture body")
	private.Visibility = "private"
	saved, e := s.Save(context.Background(), "ws", "alice", []NewMemory{private, sourceVaultInput("shared fixture body")})
	if e != nil {
		t.Fatal(e)
	}
	m, e := s.Get(context.Background(), "ws", saved[0].ID)
	if e != nil {
		t.Fatal(e)
	}
	vaultSourceAssert(t, m.Visibility == "private", "private remains private")
	files := sourceVaultEntries(t, filepath.Join(root, "ws"))
	vaultSourceAssert(t, len(files) == 1, "only shared note exported")
	content := sourceVaultRead(t, filepath.Join(root, "ws", files[0].Name()))
	vaultSourceAssert(t, strings.Contains(content, "shared fixture body"), "shared body")
	vaultSourceAssert(t, !strings.Contains(content, "creator-only fixture body"), "private body absent")
}
