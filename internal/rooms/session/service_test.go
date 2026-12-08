package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/audit"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/mcp/valuejson"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type serviceFixture struct {
	service       *Service
	store         *state.Store
	manager       *sessionmanager.Manager
	repo          *sessionsrepo.Repo
	workspace     workspaces.Workspace
	owner, actor  string
	dataDir, home string
}
type actualSettings struct{ repo *settings.SettingsRepo }

func (s actualSettings) Get(ctx context.Context, key string) (any, error) {
	raw, err := s.repo.Get(ctx, key)
	if err != nil || raw == nil {
		return nil, err
	}
	return valuejson.Decode(raw)
}

func actualServiceFixture(t *testing.T) serviceFixture {
	t.Helper()
	ctx := context.Background()
	dataDir, home, workdir := t.TempDir(), t.TempDir(), t.TempDir()
	store, err := state.Open(ctx, filepath.Join(dataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	users := identity.New(store)
	owner, err := users.Create(ctx, "owner", "private-unused-hash", "Owner", true)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := users.Create(ctx, "actor", "private-unused-hash", "Actor", false)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(store).Create(ctx, "Private room fixture", workdir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	repo := sessionsrepo.New(store)
	bus, err := events.NewBus(1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		if key == "SHELL" {
			return "/bin/sh", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(repo, bus, providers, sessionmanager.Options{DataDir: dataDir, Home: home, IngestBase: "http://127.0.0.1:1", Isolated: true, Settings: actualSettings{settings.New(store)}})
	t.Cleanup(func() { _, _, _ = manager.ShutdownForRestart(context.Background()) })
	service, err := NewService(ServiceOptions{Store: store, Manager: manager, Registry: NewRegistry(), Secrets: secrets.NewFileStore(dataDir), DataDir: dataDir, BaseURL: "http://127.0.0.1:7700"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return serviceFixture{service, store, manager, repo, workspace, owner.ID, actor.ID, dataDir, home}
}

func TestServiceInviteUsesRealSettingsAndAuditOwnerProjection(t *testing.T) {
	f := actualServiceFixture(t)
	ctx := context.Background()
	h, err := f.service.Registry().Create("s1", f.owner, "Host", "Session", "shell")
	if err != nil {
		t.Fatal(err)
	}
	invite, err := f.service.Invite(ctx, h.RoomID, f.owner, f.actor, Viewer)
	if err != nil || !strings.HasPrefix(invite.URL, "http://127.0.0.1:7700/#/room/"+h.RoomID+"/") {
		t.Fatal("daemon-origin invite", err)
	}
	if err := settings.New(f.store).Put(ctx, "room_public_origin", json.RawMessage(`"https://rooms.example.test/"`)); err != nil {
		t.Fatal(err)
	}
	invite, err = f.service.Invite(ctx, h.RoomID, f.owner, f.actor, Editor)
	if err != nil || !strings.HasPrefix(invite.URL, "https://rooms.example.test/#/room/") {
		t.Fatal("public-origin invite", err)
	}
	if _, err := f.service.Invite(ctx, h.RoomID, "intruder", "intruder", Viewer); err == nil {
		t.Fatal("foreign owner invited")
	}
	entries, err := audit.New(f.store).List(ctx, audit.AuditLogQuery{})
	if err != nil || len(entries) != 2 {
		t.Fatal("invite audit count", err)
	}
	for _, entry := range entries {
		if entry.Action != "room.invite" || entry.UserID == nil || *entry.UserID != f.actor || entry.Target == nil || *entry.Target != h.RoomID || entry.Detail != nil {
			t.Fatal("source audit actor/target/privacy")
		}
	}
}
func TestServiceOpenRefusesNonliveSessionWithoutRegistryOrArchiveSideEffects(t *testing.T) {
	f := actualServiceFixture(t)
	ctx := context.Background()
	row, err := f.repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.workspace.ID, CreatedBy: f.owner, Kind: sessionmodel.Agent, Provider: "shell", Title: "Local", CWD: f.workspace.RootPath, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Open(ctx, row, f.actor, "Host"); err == nil || err.Error() != "conflict: Start the local session before opening a room" {
		t.Fatal("nonlive open", err)
	}
	if len(f.service.Registry().All()) != 0 {
		t.Fatal("refused open allocated room")
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, "room-recaps")); !os.IsNotExist(err) {
		t.Fatal("room constructor eagerly opened recap archive")
	}
	if err := f.service.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Invite(ctx, "missing", f.owner, f.actor, Viewer); err == nil {
		t.Fatal("closed service admitted operation")
	}
}
func TestServiceListRequiresActualManagerAuthority(t *testing.T) {
	f := actualServiceFixture(t)
	if _, err := f.service.Registry().Create("s1", f.owner, "Host", "Session", "shell"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.List(context.Background(), f.owner); err == nil {
		t.Fatal("room silently substituted absent actual manager authority")
	}
}

func TestCloseOwnedCleanupPersistsBestEffortRoomAudit(t *testing.T) {
	f := actualServiceFixture(t)
	host, e := f.service.registry.Create("owned-private-session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	if e = f.service.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	rows, e := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, row := range rows {
		if row.Action == "room.closed" && row.Target != nil && *row.Target == host.RoomID {
			found = true
		}
	}
	if !found {
		t.Fatal("owned shutdown canceled audit before storage")
	}
}
