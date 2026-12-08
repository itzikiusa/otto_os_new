package personalagentsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"sync"
	"testing"
)

func privateRepo(t *testing.T) (*state.Store, *Repo) {
	t.Helper()
	s, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if _, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Private','/private-fixture','now')`); e != nil {
		t.Fatal(e)
	}
	return s, New(s)
}
func ptr[T any](v T) *T { return &v }
func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != k {
		t.Fatalf("got %v want kind %v", e, k)
	}
}
func TestSourceAgentCRUDRoundTripAndHiddenGeneration(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	in := NewPersonalAgentDefaults("ws", "Recap")
	in.SoulMD = "# Testy"
	in.CreatedBy = ptr("u1")
	a, e := r.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if a.Name != "Recap" || a.Browser || a.Provider != "claude" || !a.Enabled || string(a.Delivery) != `{"type":"none"}` || a.AdmissionGeneration != 0 {
		t.Fatal(a)
	}
	b, e := r.Update(ctx, a.ID, PersonalAgentPatch{Name: ptr("Recap 2"), Browser: ptr(true), Model: ptr("opus"), Enabled: ptr(false)})
	if e != nil {
		t.Fatal(e)
	}
	if b.Name != "Recap 2" || !b.Browser || b.Model != "opus" || b.Enabled || b.AdmissionGeneration != 1 {
		t.Fatal(b)
	}
	rows, e := r.ListByWorkspace(ctx, "ws")
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if e = r.SetChatSession(ctx, a.ID, ptr("sess-9")); e != nil {
		t.Fatal(e)
	}
	b, e = r.Get(ctx, a.ID)
	if e != nil || b.ChatSessionID == nil || *b.ChatSessionID != "sess-9" {
		t.Fatal(b, e)
	}
	wire, e := json.Marshal(b)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	json.Unmarshal(wire, &m)
	if _, ok := m["admission_generation"]; ok {
		t.Fatal("private generation leaked", string(wire))
	}
	if e = r.SetChatSession(ctx, a.ID, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE personal_agents SET delivery_json='{"broken":"\ud800"}' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	b, e = r.Get(ctx, a.ID)
	if e != nil || string(b.Delivery) != "null" {
		t.Fatal("source malformed Value fallback", b, e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.Get(ctx, a.ID)
	kind(t, e, core.NotFound)
	if e = r.Delete(ctx, "missing"); e != nil {
		t.Fatal("source delete missing is no-op", e)
	}
}
func TestSourceUserContextCASPreservesConcurrentEdits(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a, e := r.Create(ctx, NewPersonalAgentDefaults("ws", "Context"))
	if e != nil {
		t.Fatal(e)
	}
	text, v, e := r.Context(ctx, a.ID)
	if e != nil || text != "" || v != "missing" {
		t.Fatal(text, v, e)
	}
	version, e := r.SaveContext(ctx, a.ID, "missing", "first")
	if e != nil || version == "missing" {
		t.Fatal(version, e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, body := range []string{"one", "two"} {
		wg.Add(1)
		go func(b string) { defer wg.Done(); _, err := r.SaveContext(ctx, a.ID, version, b); results <- err }(body)
	}
	wg.Wait()
	close(results)
	ok, conflict := 0, 0
	for err := range results {
		if err == nil {
			ok++
		} else {
			kind(t, err, core.Conflict)
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatal(ok, conflict)
	}
	text, _, e = r.Context(ctx, a.ID)
	if e != nil || (text != "one" && text != "two") {
		t.Fatal(text, e)
	}
	_, e = r.SaveContext(ctx, a.ID, "missing", "must not overwrite")
	kind(t, e, core.Conflict)
	_, e = r.SaveContext(ctx, a.ID, version, string(make([]byte, 1024*1024+1)))
	kind(t, e, core.Invalid)
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	text, v, e = r.Context(ctx, a.ID)
	if e != nil || text != "" || v != "missing" {
		t.Fatal(text, v, e)
	}
}
