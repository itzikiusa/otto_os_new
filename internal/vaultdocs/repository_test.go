package vaultdocs

import (
	"context"
	"encoding/json"
	"testing"
)

func testRepository(t *testing.T) *Repository {
	t.Helper()
	s, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewRepository(s)
}
func row(id string, vault int64, kind, status, at string) RunRow {
	return RunRow{ID: id, VaultID: vault, WorkspaceID: "ws1", Kind: kind, State: status, Prompt: "p", Payload: "{}", StartedAt: at}
}
func TestSourceRunUpsertGetAndImmutableIdentity(t *testing.T) {
	r := testRepository(t)
	ctx := context.Background()
	a := row("r1", 1, "docs", "running", "2026-07-12T10:00:00Z")
	if e := r.Upsert(ctx, a); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, "r1")
	if e != nil || got == nil || got.State != "running" {
		t.Fatal(got, e)
	}
	a.State = "done"
	a.Payload = `{"state":"done"}`
	a.FinishedAt = strptr("2026-07-12T10:05:00Z")
	a.VaultID = 2
	a.WorkspaceID = "other"
	a.Prompt = "changed"
	if e = r.Upsert(ctx, a); e != nil {
		t.Fatal(e)
	}
	got, e = r.Get(ctx, "r1")
	if e != nil || got.State != "done" || got.Payload != a.Payload || got.FinishedAt == nil || *got.FinishedAt != *a.FinishedAt || got.VaultID != 1 || got.WorkspaceID != "ws1" || got.Prompt != "p" {
		t.Fatal(got, e)
	}
	missing, e := r.Get(ctx, "missing")
	if e != nil || missing != nil {
		t.Fatal(missing, e)
	}
}
func TestSourceRunListWorkspaceVaultOrderAndLimit(t *testing.T) {
	r := testRepository(t)
	ctx := context.Background()
	for _, v := range []RunRow{row("a", 1, "docs", "done", "2026-07-12T10:00:00Z"), row("b", 1, "refine", "done", "2026-07-12T11:00:00Z"), row("c", 2, "docs", "done", "2026-07-12T12:00:00Z")} {
		if e := r.Upsert(ctx, v); e != nil {
			t.Fatal(e)
		}
	}
	v, e := r.ListForVault(ctx, "ws1", 1, 50)
	if e != nil || len(v) != 2 || v[0].ID != "b" || v[1].ID != "a" {
		t.Fatal(v, e)
	}
	v, e = r.ListForVault(ctx, "ws1", 1, 1)
	if e != nil || len(v) != 1 {
		t.Fatal(v, e)
	}
	v, e = r.ListForVault(ctx, "ws1", 2, 50)
	if e != nil || len(v) != 1 || v[0].ID != "c" {
		t.Fatal(v, e)
	}
	v, e = r.ListForVault(ctx, "ws1", 3, 50)
	if e != nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	f := row("d", 1, "docs", "done", "2026-07-12T13:00:00Z")
	f.WorkspaceID = "ws2"
	if e = r.Upsert(ctx, f); e != nil {
		t.Fatal(e)
	}
	v, e = r.ListForVault(ctx, "ws1", 1, 50)
	if e != nil || len(v) != 2 {
		t.Fatal(v, e)
	}
	v, e = r.ListForVault(ctx, "ws2", 1, 50)
	if e != nil || len(v) != 1 || v[0].ID != "d" {
		t.Fatal(v, e)
	}
}
func TestSourceUnfinishedExactStates(t *testing.T) {
	r := testRepository(t)
	ctx := context.Background()
	for _, status := range []string{"running", "summarizing", "reviewing", "revising", "done", "done_with_findings", "error", "cancelled", "interrupted"} {
		if e := r.Upsert(ctx, row(status, 1, "docs", status, "2026-07-12T10:00:00Z")); e != nil {
			t.Fatal(e)
		}
	}
	v, e := r.ListUnfinished(ctx)
	if e != nil || len(v) != 4 {
		t.Fatal(v, e)
	}
	seen := map[string]bool{}
	for _, a := range v {
		seen[a.State] = true
	}
	for _, status := range []string{"running", "summarizing", "reviewing", "revising"} {
		if !seen[status] {
			t.Fatal(seen)
		}
	}
}
func TestSourceRunPayloadDefaultsAndFlatStateWins(t *testing.T) {
	r := row("r", 1, "docs", "interrupted", "2026-07-12T10:00:00Z")
	r.Payload = `{"id":"r","ws_id":"ws1","vault_id":1,"prompt":"p","target_dir":"","state":"running","agents":[],"summarizer":{"provider":"claude","state":"skipped"},"written":[],"started_at":"t"}`
	v, e := RowToRun(r)
	if e != nil || v.State != "interrupted" || v.Kind != "docs" || v.NotePath != "" || v.Review.State != "skipped" || v.Review.MaxIterations != 3 {
		t.Fatal(v, e)
	}
	b, e := json.Marshal(v)
	if e != nil || len(b) == 0 {
		t.Fatal(e)
	}
	r.Payload = `{"state":"running"}`
	if _, e = RowToRun(r); e == nil {
		t.Fatal("missing required payload fields accepted")
	}
}
func strptr(s string) *string { return &s }
