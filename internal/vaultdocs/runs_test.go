package vaultdocs

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/vault"
	"testing"
)

func runReadFixture(t *testing.T) (*Service, identity.User) {
	t.Helper()
	s := registryFixture(t)
	s.roles = access.NewRoleChecker(s.store)
	home := t.TempDir()
	e, err := vault.New(s.ctx, s.store, vault.Options{Home: &home, DisableWatch: true})
	if err != nil {
		t.Fatal(err)
	}
	s.vault = e
	t.Cleanup(e.Close)
	return s, identity.User{ID: "root", IsRoot: true}
}
func TestSourceRunReadHistoryMalformedAndLiveOverlay(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := context.Background()
	v := recoveryRun()
	v.State = "done"
	if e := s.repo.Upsert(ctx, RunToRow(v)); e != nil {
		t.Fatal(e)
	}
	got, e := s.GetRun(ctx, u, v.ID)
	if e != nil || got.State != "done" {
		t.Fatal(got, e)
	}
	if e = s.insertRun(ctx, v); e != nil {
		t.Fatal(e)
	}
	s.runsMu.Lock()
	s.runs[v.ID].run.State = "running"
	s.runsMu.Unlock()
	got, e = s.GetRun(ctx, u, v.ID)
	if e != nil || got.State != "running" {
		t.Fatal(got, e)
	}
	bad := RunToRow(v)
	bad.ID = "bad"
	bad.Payload = "broken"
	if e = s.repo.Upsert(ctx, bad); e != nil {
		t.Fatal(e)
	}
	if _, e = s.GetRun(ctx, u, "bad"); !runErrorKind(e, core.NotFound) {
		t.Fatal(e)
	}
	if _, e = s.GetRun(ctx, identity.User{ID: "outsider"}, v.ID); !runErrorKind(e, core.Forbidden) {
		t.Fatal(e)
	}
}
func TestSourceResolveDispositionValidationAndState(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := context.Background()
	if _, e := s.ResolveRun(ctx, u, "missing", "bad"); !runErrorKind(e, core.Invalid) {
		t.Fatal(e)
	}
	v := recoveryRun()
	v.State = "done_with_findings"
	if e := s.repo.Upsert(ctx, RunToRow(v)); e != nil {
		t.Fatal(e)
	}
	got, e := s.ResolveRun(ctx, u, v.ID, "fixed")
	if e != nil || got.State != "done" || got.Review.Outcome == nil || *got.Review.Outcome != "resolved_fixed" {
		t.Fatal(got, e)
	}
	if _, e = s.ResolveRun(ctx, u, v.ID, "ok"); !runErrorKind(e, core.Conflict) {
		t.Fatal(e)
	}
	bad := RunToRow(v)
	bad.ID = "bad"
	bad.Payload = "broken"
	s.repo.Upsert(ctx, bad)
	if _, e = s.ResolveRun(ctx, u, "bad", "ok"); !runErrorKind(e, core.Internal) {
		t.Fatal(e)
	}
}
func TestSourceRunListScopedNewestLiveRegistryOnlyAndLimit(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := context.Background()
	id, e := s.vault.Store().CreateVault(ctx, "ws1", "v", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	v := recoveryRun()
	v.VaultID = id
	v.State = "done"
	v.StartedAt = "a"
	if e = s.repo.Upsert(ctx, RunToRow(v)); e != nil {
		t.Fatal(e)
	}
	live := cloneRun(v)
	live.ID = "live"
	live.StartedAt = "b"
	if e = s.insertRun(ctx, live); e != nil {
		t.Fatal(e)
	}
	if _, e = s.repo.Delete(ctx, live.ID); e != nil {
		t.Fatal(e)
	}
	limit := int64(1)
	got, e := s.ListRuns(ctx, u, "ws1", id, &limit)
	if e != nil || len(got) != 2 || got[0].ID != "live" || got[1].ID != v.ID {
		t.Fatal(got, e)
	}
	got, e = s.ListRuns(ctx, u, "another", id, nil)
	if e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
}
func TestSourceDeleteRequiresDurableTerminalAndUsesLiveState(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := context.Background()
	v := recoveryRun()
	if e := s.insertRun(ctx, v); e != nil {
		t.Fatal(e)
	}
	if e := s.DeleteRun(ctx, u, v.ID); !runErrorKind(e, core.Conflict) {
		t.Fatal(e)
	}
	s.finishRun(v.ID, "cancelled", nil)
	if e := s.DeleteRun(ctx, u, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.snapshot(v.ID); ok {
		t.Fatal("deleted registry survives")
	}
	if row, e := s.repo.Get(ctx, v.ID); e != nil || row != nil {
		t.Fatal(row, e)
	}
}

func runErrorKind(e error, kind core.Kind) bool {
	var typed core.Error
	return errors.As(e, &typed) && typed.Kind == kind
}
