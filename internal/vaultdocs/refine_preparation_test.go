package vaultdocs

import (
	"context"
	"testing"
)

func TestRefineResetFencesPreparationEvenForRehydratedSession(t *testing.T) {
	s, u := runReadFixture(t)
	ctx := context.Background()
	vid, err := s.vault.Store().CreateVault(ctx, "ws1", "owned", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	key := refineKey{"ws1", u.ID, vid, "note.md"}
	s.refines = map[refineKey]refineEntry{key: {sessionID: strptr("previous-private-session")}}
	prepared := s.refineBinding(ctx, key)
	if prepared.sessionID == nil {
		t.Fatal("fixture lost source rehydrated binding")
	}
	if _, err = s.ResetRefineSession(ctx, u, key.workspace, key.vaultID, key.path); err != nil {
		t.Fatal(err)
	}
	after := s.refineBinding(ctx, key)
	if after.turnID == prepared.turnID {
		t.Fatal("reset did not advance preparation generation")
	}
	if after.running || after.sessionID != nil {
		t.Fatal("reset retained old conversation", after)
	}
	if err := s.claimRefinePreparation(key, prepared.turnID, "stale-turn"); err == nil {
		t.Fatal("stale preparation was admitted after reset")
	}
	if err := s.claimRefinePreparation(key, after.turnID, "fresh-turn"); err != nil {
		t.Fatal("fresh preparation rejected", err)
	}
	if err := s.claimRefinePreparation(key, "fresh-turn", "overlap"); err == nil {
		t.Fatal("overlapping turn accepted")
	}
	s.updateRefineEntry(key, "stale-turn", strptr("stale-session"), true)
	current := s.refineBinding(ctx, key)
	if current.turnID != "fresh-turn" || !current.running || current.sessionID != nil {
		t.Fatal("stale callback changed fresh turn", current)
	}
}
