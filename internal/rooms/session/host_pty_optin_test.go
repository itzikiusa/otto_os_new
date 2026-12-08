package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/audit"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

// Root owns execution. Ordinary worker gates compile but never opt in to this
// actual /bin/sh PTY. No installed agent CLI, user HOME or daemon is contacted.
func rootPrivateShell(t *testing.T, f serviceFixture) sessionmodel.Session {
	t.Helper()
	provider := "shell"
	row, err := f.manager.Create(context.Background(), f.workspace, f.owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'room-fixture-ready\n'; while IFS= read -r value; do printf 'room-fixture:%s\n' "$value"; done`}, CWD: &f.workspace.RootPath, Env: [][2]string{{"HOME", f.home}, {"PATH", "/usr/bin:/bin"}, {"ENV", "/dev/null"}, {"BASH_ENV", "/dev/null"}, {"ZDOTDIR", f.home}}})
	if err != nil {
		t.Fatal(err)
	}
	handle := f.manager.LiveHandle(row.ID)
	if handle == nil {
		t.Fatal("actual PTY handle absent")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if handle.HasExited() {
			t.Fatal("owned fixture exited before authority proof")
		}
		if strings.Contains(string(handle.ScreenSnapshot()), "room-fixture-ready") {
			return row
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("actual fixture output was not observed")
	return sessionmodel.Session{}
}
func TestRootOnlyRoomAuthoritySyncUsesActualOwnedPTYManager(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-owned isolated PTY opt-in")
	}
	f := actualServiceFixture(t)
	row := rootPrivateShell(t, f)
	ctx := context.Background()
	h, err := f.service.registry.Create(row.ID, f.owner, "Host", "Session", "shell")
	if err != nil {
		t.Fatal(err)
	}
	room, err := f.service.registry.Get(h.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if f.service.syncAuthority(room) == nil {
		t.Fatal("absent real authority accepted")
	}
	if err := f.manager.BeginRoomAuthority(ctx, row.ID, "other", f.owner, "other-host"); err != nil {
		t.Fatal(err)
	}
	if f.service.syncAuthority(room) == nil {
		t.Fatal("another room authority accepted")
	}
	f.manager.EndRoomAuthority(row.ID, "other")
	if err := f.manager.BeginRoomAuthority(ctx, row.ID, h.RoomID, f.owner, h.MemberID); err != nil {
		t.Fatal(err)
	}
	guest := "guest"
	for f.manager.RoomAuthoritySnapshot(row.ID).Epoch < 7 {
		if _, err := f.manager.SetRoomDriver(ctx, row.ID, h.RoomID, &guest); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.service.syncAuthority(room); err != nil || room.driver != "guest" || room.grantEpoch != 7 {
		t.Fatal("actual manager driver/epoch not followed", err)
	}
	room.mu.Lock()
	err = f.service.effect(ctx, room, Effect{Kind: DriverEffect})
	room.mu.Unlock()
	if err != nil || room.driver != h.MemberID || room.grantEpoch != 8 {
		t.Fatal("actual driver effect did not resync", err)
	}
	room.mu.Lock()
	err = f.service.effect(ctx, room, Effect{Kind: EndEffect})
	room.mu.Unlock()
	if err != nil || !room.ended || f.manager.RoomAuthoritySnapshot(row.ID) != nil {
		t.Fatal("real room authority not released", err)
	}
	if handle := f.manager.LiveHandle(row.ID); handle == nil || handle.HasExited() {
		t.Fatal("room end killed or replaced actual session")
	}
	entries, err := audit.New(f.store).List(ctx, audit.AuditLogQuery{})
	if err != nil || len(entries) != 1 || entries[0].Action != "room.closed" {
		t.Fatal("actual closed audit", err)
	}
}
func TestRootOnlyRoomHostConnectEffectsAndCloseJoinActualManager(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-owned isolated PTY opt-in")
	}
	f := actualServiceFixture(t)
	row := rootPrivateShell(t, f)
	ctx := context.Background()
	h, err := f.service.Open(ctx, row, f.actor, "Host")
	if err != nil {
		t.Fatal(err)
	}
	connection, err := f.service.Connect(ctx, h.RoomID, h.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Notices.Close()
	invite, err := f.service.Invite(ctx, h.RoomID, f.owner, f.actor, Editor)
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.service.registry.Join(h.RoomID, invite.Invite, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	guestConnection, err := f.service.Connect(ctx, h.RoomID, g.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	defer guestConnection.Notices.Close()
	if guestConnection.Initial.Admission != Pending || guestConnection.Initial.SessionID != nil {
		t.Fatal("pending connection exposed session")
	}
	if _, err := f.service.Apply(ctx, h.RoomID, h.MemberID, connection.Generation, Action{Type: "admit", MemberID: g.MemberID, Role: Editor}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Apply(ctx, h.RoomID, h.MemberID, connection.Generation, Action{Type: "grant_control", MemberID: g.MemberID}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.service.registry.Snapshot(h.RoomID, g.MemberID)
	if err != nil || snapshot.DriverMemberID == nil || *snapshot.DriverMemberID != g.MemberID {
		t.Fatal("actual host grant not synchronized", err)
	}
	f.service.Disconnect(ctx, h.RoomID, g.MemberID, guestConnection.Generation)
	newConnection, err := f.service.Connect(ctx, h.RoomID, g.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	defer newConnection.Notices.Close()
	if newConnection.Generation != guestConnection.Generation+1 {
		t.Fatal("reconnect failed to fence generation")
	}
	if _, err := f.service.Apply(ctx, h.RoomID, g.MemberID, guestConnection.Generation, Action{Type: "heartbeat"}); err == nil {
		t.Fatal("stale socket operated after reconnect")
	}
	if err := f.service.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if f.manager.RoomAuthoritySnapshot(row.ID) != nil || len(f.service.registry.All()) != 0 {
		t.Fatal("service close retained authority/worker registry")
	}
	if handle := f.manager.LiveHandle(row.ID); handle == nil || handle.HasExited() {
		t.Fatal("service close killed actual session")
	}
}

func TestRootOnlyRecapCapturesOwnedPTYAndStopsAfterExplicitFinalization(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-owned isolated PTY opt-in")
	}
	f := actualServiceFixture(t)
	row := rootPrivateShell(t, f)
	room, c, a, host := captureFixture(t)
	room.mu.Lock()
	c.handle = f.manager.LiveHandle(row.ID)
	room.mu.Unlock()
	if _, e := room.Apply(host.MemberID, Action{Type: "recap_consent", Epoch: 1, Allow: true}); e != nil {
		t.Fatal(e)
	}
	if _, e := room.Apply(host.MemberID, Action{Type: "recap_start", Epoch: 1}); e != nil {
		t.Fatal(e)
	}
	if e := c.handle.Write([]byte("recap-owned-evidence\n")); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		events, e := a.Detail(0, 100)
		if e != nil {
			t.Fatal(e)
		}
		for _, event := range events.Events {
			if event.Payload.Kind() == "terminal" {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !found {
		t.Fatal("owned terminal output was not archived")
	}
	if _, e := room.Apply(host.MemberID, Action{Type: "recap_stop"}); e != nil {
		t.Fatal(e)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s, e := room.Snapshot(host.MemberID)
		if e != nil {
			t.Fatal(e)
		}
		if s.Recap != nil && s.Recap.State == "stopped" {
			if c.handle.HasExited() {
				t.Fatal("stopping recap killed shared terminal")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("explicit finalization did not finish")
}

func TestRootOnlyRecapOwnerCreationUsesActualStoreManagerAndMissingSpeechDecision(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-owned isolated PTY opt-in")
	}
	f := actualServiceFixture(t)
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", f.home)
	row := rootPrivateShell(t, f)
	host, e := f.service.Open(context.Background(), row, f.owner, "Host")
	if e != nil {
		t.Fatal(e)
	}
	socket, e := f.service.Connect(context.Background(), host.RoomID, host.MemberID)
	if e != nil {
		t.Fatal(e)
	}
	defer socket.Notices.Close()
	if _, e = f.service.CreateRecap(context.Background(), f.owner, host.RoomID, false); e == nil {
		t.Fatal("missing speech accepted without explicit owner decision")
	}
	if _, e = os.Stat(filepath.Join(f.dataDir, "room-recaps")); !os.IsNotExist(e) {
		t.Fatal("refused creation opened archive store")
	}
	metadata, e := f.service.CreateRecap(context.Background(), f.owner, host.RoomID, true)
	if e != nil || metadata.SpeechAvailable || metadata.SpeechError == nil {
		t.Fatal("actual archive creation did not record unavailable speech", e)
	}
	if _, e = f.service.CreateRecap(context.Background(), f.owner, host.RoomID, true); e == nil {
		t.Fatal("second active capture accepted")
	}
	for _, a := range []Action{{Type: "recap_consent", Epoch: 1, Allow: true}, {Type: "recap_start", Epoch: 1}} {
		if _, e = f.service.Apply(context.Background(), host.RoomID, host.MemberID, socket.Generation, a); e != nil {
			t.Fatal(e)
		}
	}
	disk, e := f.service.archiveStore()
	if e != nil {
		t.Fatal(e)
	}
	archive, e := disk.Get(metadata.ID, f.owner)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.service.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if archive.Metadata().Status != "stopped" {
		t.Fatal("Close did not persist stopped capture")
	}
	if h := f.manager.LiveHandle(row.ID); h == nil || h.HasExited() {
		t.Fatal("closing capture killed original owned PTY")
	}
}
