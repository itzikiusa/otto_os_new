package memory

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"testing"
)

func TestMemorySourceUpdateForgetAndVisibleLinks(t *testing.T) {
	s, store := memoryFixture(t)
	ctx := context.Background()
	a := sourceVaultInput("first unique body")
	b := sourceVaultInput("second private body")
	b.Visibility = "private"
	rows, e := s.Save(ctx, "ws", "alice", []NewMemory{a, b})
	if e != nil {
		t.Fatal(e)
	}
	title, body := "edited", "fresh searchable edit"
	m, e := s.Update(ctx, "ws", rows[0].ID, MemoryPatch{Title: &title, Body: &body})
	if e != nil || m.Title != title || m.Body != body || m.Version != 2 || m.ContentHash != ContentHash(body) {
		t.Fatal(m, e)
	}
	collision := b.Body
	if _, e = s.Update(ctx, "ws", m.ID, MemoryPatch{Body: &collision}); e == nil {
		t.Fatal("accepted unique collision")
	}
	var p core.Error
	if !errors.As(e, &p) || p.Kind != core.Conflict {
		t.Fatal(e)
	}
	if _, e = store.Writer.ExecContext(ctx, "INSERT INTO memory_links(src_id,dst_id,rel,weight,created_at)VALUES(?,?,?,?,?)", m.ID, rows[1].ID, "related", .5, "now"); e != nil {
		t.Fatal(e)
	}
	links, e := s.Links(ctx, "ws", m.ID)
	if e != nil || len(links) != 1 {
		t.Fatal(links, e)
	}
	viewer := "bob"
	visible, e := s.LinksVisible(ctx, "ws", m.ID, &viewer)
	if e != nil || len(visible) != 0 {
		t.Fatal(visible, e)
	}
	viewer = "alice"
	visible, e = s.LinksVisible(ctx, "ws", m.ID, &viewer)
	if e != nil || len(visible) != 1 {
		t.Fatal(visible, e)
	}
	if e = s.Forget(ctx, "ws", m.ID); e != nil {
		t.Fatal(e)
	}
	m, e = s.Get(ctx, "ws", m.ID)
	if e != nil || m.Active || m.ForgottenAt != nil || m.UndoToken != nil {
		t.Fatal(m, e)
	}
	q := "fresh searchable edit"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &q, IncludeInactive: true, Mode: Keyword})
	if e != nil || len(hits) == 0 {
		t.Fatal(hits, e)
	}
	if e = s.Forget(ctx, "ws", "missing"); e != nil {
		t.Fatal("source forget absent row is success", e)
	}
}
func TestRemoteSourceGovernanceStillUsesLocalRepo(t *testing.T) {
	local, store := memoryFixture(t)
	ctx := context.Background()
	rows, e := local.Save(ctx, "ws", "alice", []NewMemory{sourceVaultInput("local governance row")})
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) }))
	defer h.Close()
	remote, e := NewRemote(store, h.URL, "member")
	if e != nil {
		t.Fatal(e)
	}
	defer remote.Close()
	m, e := remote.SetState(ctx, "ws", rows[0].ID, "stale")
	if e != nil || m.State != "stale" {
		t.Fatal(m, e)
	}
	forgot, e := remote.SoftForget(ctx, "ws", m.ID)
	if e != nil {
		t.Fatal(e)
	}
	m, e = remote.UndoForget(ctx, "ws", forgot.UndoToken)
	if e != nil || !m.Active {
		t.Fatal(m, e)
	}
	if calls != 0 {
		t.Fatal("local source governance dispatched remote", calls)
	}
}
