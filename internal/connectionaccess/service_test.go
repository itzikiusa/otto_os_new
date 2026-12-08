package connectionaccess

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func connectionAccessFixture(t *testing.T) (*state.Store, connectionsrepo.Connection) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, id := range []string{"alice", "bob"} {
		if _, err := store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?, 'synthetic',?,0,'2026-01-01T00:00:00Z')`, id, id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','w','/private/synthetic','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	wid := "w"
	conn, err := connectionsrepo.New(store).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &wid, Name: "SSH", Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"fixture.invalid","user":"synthetic"}`), CreatedBy: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	return store, conn
}
func requireKind(t *testing.T, err error, want core.Kind) {
	t.Helper()
	var actual core.Error
	if !errors.As(err, &actual) || actual.Kind != want {
		t.Fatal(err, want)
	}
}

func TestSourceConnectionLegacySkipsActorFeatureAndResourceGate(t *testing.T) {
	store, conn := connectionAccessFixture(t)
	// New connection inserts are governed by the real migration trigger. Model
	// a pre-policy legacy row explicitly in this private database; production
	// defaults and the source early-return predicates stay unchanged.
	if _, err := store.Writer.Exec("DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?", conn.ID); err != nil {
		t.Fatal(err)
	}
	service, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	enforced, err := service.Enforced(context.Background(), conn.ID)
	if err != nil || enforced {
		t.Fatal(enforced, err)
	}
	if err := service.Check(context.Background(), conn, "not-an-actor", "shell"); err != nil {
		t.Fatal("source legacy must return before actor reload", err)
	}
	if err := service.AuthorizeByID(context.Background(), conn.ID, "not-an-actor", "shell"); err != nil {
		t.Fatal(err)
	}
	requireKind(t, service.AuthorizeByID(context.Background(), "absent", "not-an-actor", "shell"), core.NotFound)
}

func TestSourceConnectionEnforcedFreshActorFeatureMembershipDiscoverAndShell(t *testing.T) {
	ctx := context.Background()
	store, conn := connectionAccessFixture(t)
	service, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	_, err = access.NewResourceAccessRepo(store).InitializeOwnerPolicy(ctx, access.Connection, conn.ID, "alice", []string{"discover", "shell"}, []string{"discover", "shell"}, access.AccessActor{RealUserID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	requireKind(t, service.Check(ctx, conn, "alice", "shell"), core.Forbidden)
	if _, err := store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('alice','connections','view'),('bob','connections','view')`); err != nil {
		t.Fatal(err)
	}
	requireKind(t, service.Check(ctx, conn, "alice", "shell"), core.NotFound)
	if _, err := store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('w','alice','viewer'),('w','bob','viewer')`); err != nil {
		t.Fatal(err)
	}
	if err := service.AuthorizeByID(ctx, conn.ID, "alice", "shell"); err != nil {
		t.Fatal(err)
	}
	requireKind(t, service.AuthorizeByID(ctx, conn.ID, "bob", "shell"), core.NotFound)
	if _, err := store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='alice'`); err != nil {
		t.Fatal(err)
	}
	requireKind(t, service.Check(ctx, conn, "alice", "shell"), core.Forbidden)
	// Source root identity remains usable under a caller's separate consent
	// withholding; this neutral leaf accepts actor ID and reloads actual data.
	if _, err := store.Writer.Exec(`UPDATE users SET disabled=0,is_root=1 WHERE id='alice'`); err != nil {
		t.Fatal(err)
	}
	if err := service.Check(ctx, conn, "alice", "shell"); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionAuthorityRequiresActualSelectedStore(t *testing.T) {
	store, _ := connectionAccessFixture(t)
	service, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := connectionAccessFixture(t)
	if !service.UsesStore(store) || service.UsesStore(foreign) || service.UsesStore(nil) {
		t.Fatal("authority substituted selected Store")
	}
	if value, err := New(nil); err == nil || value != nil {
		t.Fatal(value, err)
	}
}
