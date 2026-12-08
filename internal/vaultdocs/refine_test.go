package vaultdocs

import (
	"context"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestSourceRefineBindingAndDetachScopedToWorkspaceAndCreator(t *testing.T) {
	s, _ := runReadFixture(t)
	ctx := context.Background()
	users := identity.New(s.store)
	alice, e := users.Create(ctx, "alice", "unused", "Alice", true)
	if e != nil {
		t.Fatal(e)
	}
	bob, e := users.Create(ctx, "bob", "unused", "Bob", true)
	if e != nil {
		t.Fatal(e)
	}
	wr := workspaces.New(s.store)
	wa, e := wr.Create(ctx, "A", t.TempDir(), alice.ID)
	if e != nil {
		t.Fatal(e)
	}
	wb, e := wr.Create(ctx, "B", t.TempDir(), alice.ID)
	if e != nil {
		t.Fatal(e)
	}
	sr := sessionsrepo.New(s.store)
	sa, e := sr.Create(ctx, sessionsrepo.NewSession{WorkspaceID: wa.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "a", CWD: wa.RootPath, CreatedBy: alice.ID})
	if e != nil {
		t.Fatal(e)
	}
	sb, e := sr.Create(ctx, sessionsrepo.NewSession{WorkspaceID: wb.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "b", CWD: wb.RootPath, CreatedBy: alice.ID})
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	s.manager = sessionmanager.New(sr, bus, meta.NewRegistry(nil, meta.Host{}), sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
	t.Cleanup(func() { s.manager.ShutdownAll(context.Background()); bus.Close() })
	vid, e := s.vault.Store().CreateVault(ctx, wa.ID, "Global", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	run := recoveryRun()
	run.WorkspaceID = wa.ID
	run.VaultID = vid
	run.Kind = "refine"
	run.NotePath = "note.md"
	run.State = "done"
	run.Agents = run.Agents[:1]
	run.Agents[0].SessionID = &sa.ID
	run.StartedAt = "a"
	if e = s.repo.Upsert(ctx, RunToRow(run)); e != nil {
		t.Fatal(e)
	}
	other := cloneRun(run)
	other.ID = "newer-other-workspace"
	other.WorkspaceID = wb.ID
	other.StartedAt = "z"
	other.Agents[0].SessionID = &sb.ID
	s.repo.Upsert(ctx, RunToRow(other))
	latest, e := s.repo.LatestRefineForNote(ctx, vid, "note.md")
	if e != nil || latest.ID != other.ID {
		t.Fatal(latest, e)
	}
	read := func(ws string, u identity.User) *string {
		v, e := s.RefineSession(ctx, u, ws, vid, "note.md")
		if e != nil {
			t.Fatal(e)
		}
		return v.SessionID
	}
	if p := read(wa.ID, alice); p == nil || *p != sa.ID {
		t.Fatal(p)
	}
	if p := read(wa.ID, bob); p != nil {
		t.Fatal("cross-user inheritance", p)
	}
	if p := read(wb.ID, bob); p != nil {
		t.Fatal("cross-workspace inheritance", p)
	}
	if p := read(wb.ID, alice); p == nil || *p != sb.ID {
		t.Fatal(p)
	}
	v, e := s.ResetRefineSession(ctx, bob, wa.ID, vid, "note.md")
	if e != nil || v.Running {
		t.Fatal(v, e)
	}
	if p := read(wa.ID, alice); p == nil || *p != sa.ID {
		t.Fatal("other reset detached Alice", p)
	}
	v, e = s.ResetRefineSession(ctx, alice, wa.ID, vid, "note.md")
	if e != nil || v.Running {
		t.Fatal(v, e)
	}
	if p := read(wa.ID, alice); p != nil {
		t.Fatal("reset tombstone rehydrated", p)
	}
}
func TestSourceDetachedRefineCallbackFencesResetAndNewTurn(t *testing.T) {
	s := registryFixture(t)
	key := refineKey{"ws", "owner", 1, "note.md"}
	s.refines = map[refineKey]refineEntry{key: {running: true, turnID: "old"}}
	sid := "old-session"
	s.updateRefineEntry(key, "old", &sid, false)
	if p := s.refines[key].sessionID; p == nil || *p != sid {
		t.Fatal(p)
	}
	s.refines[key] = refineEntry{}
	s.updateRefineEntry(key, "old", &sid, true)
	if s.refines[key].sessionID != nil {
		t.Fatal("reset resurrected")
	}
	newSID := "new-session"
	s.refines[key] = refineEntry{sessionID: &newSID, running: true, turnID: "new"}
	s.updateRefineEntry(key, "old", &sid, true)
	got := s.refines[key]
	if !got.running || got.sessionID == nil || *got.sessionID != newSID {
		t.Fatal(got)
	}
}
