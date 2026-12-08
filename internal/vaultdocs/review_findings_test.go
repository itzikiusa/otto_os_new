package vaultdocs

import (
	"context"
	"otto/internal/vault"
	"testing"
)

func TestReviewFinishOwnsDetailAndInvalidVaultFailsClosed(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	detail := "original"
	s.finishRun(v.ID, "error", &detail)
	detail = "mutated"
	got, _ := s.snapshot(v.ID)
	if got.Error == nil || *got.Error != "original" {
		t.Fatal("caller aliased live error", got.Error)
	}
	if _, e := New(context.Background(), Options{Store: s.store, Vault: &vault.Engine{}}); e == nil {
		t.Fatal("zero Engine accepted")
	}
}
func TestReviewDuplicateRunCannotReplaceActiveOwner(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	s.runsMu.Lock()
	old := s.runs[v.ID]
	s.runsMu.Unlock()
	if e := s.insertRun(context.Background(), v); e == nil {
		t.Fatal("duplicate run replaced owner")
	}
	s.runsMu.Lock()
	still := s.runs[v.ID]
	s.runsMu.Unlock()
	if old != still {
		t.Fatal("existing owner overwritten")
	}
}
