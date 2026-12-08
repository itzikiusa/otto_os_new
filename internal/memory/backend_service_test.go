package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteServiceDispatchPreservesLocalGovernanceAndNoFTSWarm(t *testing.T) {
	_, store := memoryFixture(t)
	calls := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case strings.HasSuffix(r.URL.Path, "/search"):
			var q MemoryQuery
			_ = json.NewDecoder(r.Body).Decode(&q)
			if q.K != 20 {
				t.Error(q.K)
			}
			_ = json.NewEncoder(w).Encode([]MemoryHit{})
		case r.Method == "POST":
			_ = json.NewEncoder(w).Encode(remoteFixtureMemory("remote"))
		case r.URL.Path == "/api/v1/workspaces/ws/memories":
			_ = json.NewEncoder(w).Encode([]Memory{})
		default:
			_ = json.NewEncoder(w).Encode(remoteFixtureMemory("remote"))
		}
	}))
	defer h.Close()
	s, e := NewRemote(store, h.URL, "member")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	if s.WarmFTS(ctx) {
		t.Fatal("remote warmed local FTS")
	}
	if _, e = s.SaveDetailed(ctx, "ws", "ignored", []NewMemory{DefaultNewMemory()}); e == nil || e.Error() != "invalid: detailed save must run on the memory host" {
		t.Fatal(e)
	}
	if calls != 0 {
		t.Fatal(calls)
	}
	if _, e = s.Save(ctx, "ws", "ignored", []NewMemory{DefaultNewMemory()}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(ctx, "ws", "remote"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.List(ctx, "ws", ListFilter{}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Search(ctx, "ws", MemoryQuery{}); e != nil {
		t.Fatal(e)
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	var count int
	if e = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM memories").Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
	if local, e := s.FindByHash(ctx, "ws", "product", Workspace, nil, "absent"); e != nil || local != nil {
		t.Fatal("FindByHash must remain actual local source repo", local, e)
	}
	if calls != 4 {
		t.Fatal("local source repo was proxied")
	}
}
func TestVaultServiceCommittedFailureRepairPrivateAndReindex(t *testing.T) {
	_, store := memoryFixture(t)
	root := filepath.Join(t.TempDir(), "vault")
	if e := os.WriteFile(root, []byte("block directory"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := NewWithVault(store, root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	n := DefaultNewMemory()
	n.Scope = Workspace
	n.Kind = "fact"
	n.Title = "Shared note"
	n.Body = "external webhook verification"
	n.SourceKind = "manual"
	if _, e = s.Save(ctx, "ws", "alice", []NewMemory{n}); e == nil || !strings.Contains(e.Error(), "saved; vault export failed:") || !strings.Contains(e.Error(), "retry the same save") {
		t.Fatal(e)
	}
	rows, e := s.List(ctx, "ws", ListFilter{})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	id := rows[0].ID
	if e = os.Remove(root); e != nil {
		t.Fatal(e)
	}
	saved, e := s.Save(ctx, "ws", "alice", []NewMemory{n})
	if e != nil || len(saved) != 1 || saved[0].ID != id {
		t.Fatal(saved, e)
	}
	v := NewVaultWriter(root)
	p := v.NotePath("ws", &saved[0])
	if e = os.WriteFile(p, []byte("human edits"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Save(ctx, "ws", "alice", []NewMemory{n}); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "human edits" {
		t.Fatal("overwrote human file")
	}
	n.Body = "private must not appear"
	n.Visibility = "private"
	private, e := s.Save(ctx, "ws", "alice", []NewMemory{n})
	if e != nil || private[0].Visibility != "private" {
		t.Fatal(private, e)
	}
	entries, _ := os.ReadDir(v.WorkspaceDir("ws"))
	if len(entries) != 1 {
		t.Fatal(entries)
	}
	input := t.TempDir()
	if e = os.WriteFile(filepath.Join(input, "import.md"), []byte("---\ntitle: external\n---\nexternal searchable zebra"), 0600); e != nil {
		t.Fatal(e)
	}
	count, e := s.ReindexVault(ctx, "ws", "alice", input)
	if e != nil || count != 1 {
		t.Fatal(count, e)
	}
	text := "zebra"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &text, Mode: Keyword})
	if e != nil || len(hits) == 0 {
		t.Fatal(hits, e)
	}
}
