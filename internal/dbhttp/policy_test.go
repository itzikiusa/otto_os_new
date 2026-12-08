package dbhttp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/state/testfixture"
	"testing"
)

var policyTemplate *testfixture.Pool

func TestMain(m *testing.M) {
	dir, e := os.MkdirTemp("", "otto-dbhttp-test-")
	if e != nil {
		panic(e)
	}
	policyTemplate, e = testfixture.New(context.Background(), dir)
	if e != nil {
		panic(e)
	}
	code := m.Run()
	if e = policyTemplate.Close(); e != nil {
		code = 1
	}
	if e = os.RemoveAll(dir); e != nil {
		code = 1
	}
	os.Exit(code)
}
func must[T any](value T, e error) T {
	if e != nil {
		panic(e)
	}
	return value
}
func ok(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

type policyOnlyDriver struct {
	model.Driver
	engine model.Engine
}

func (d *policyOnlyDriver) Engine() model.Engine { return d.engine }

type policyOnlyParser struct{ sqlast.Parser }

func fixture(t *testing.T) (*policy, *state.Store, *dbviewer.Service, connectionsrepo.Connection) {
	t.Helper()
	store, _, e := policyTemplate.Clone(context.Background(), t.TempDir())
	ok(t, e)
	t.Cleanup(func() { store.Close() })
	for _, id := range []string{"alice", "bob", "root"} {
		_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture',?,?, '2026-01-01T00:00:00Z')`, id, id, id, id == "root")
		ok(t, e)
		_, e = store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES(?,'database','view')`, id)
		ok(t, e)
	}
	_, e = store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','fixture','/fixture','2026-01-01T00:00:00Z')`)
	ok(t, e)
	_, e = store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','alice','editor'),('w','bob','viewer')`)
	ok(t, e)
	connection := must(connectionsrepo.New(store).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: ptr("w"), Name: "fixture", Kind: connectionsrepo.Redis, Params: json.RawMessage(`{"host":"fixture.invalid"}`), CreatedBy: "alice"}))
	_, e = store.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, connection.ID)
	ok(t, e)
	_, e = store.Writer.Exec(`DELETE FROM resource_access_policy_versions WHERE resource_kind='connection' AND resource_id=?`, connection.ID)
	ok(t, e)
	drivers := []model.Driver{}
	for _, engine := range []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Postgres, model.Clickhouse} {
		drivers = append(drivers, &policyOnlyDriver{engine: engine})
	}
	service := must(dbviewer.New(store, dbviewer.Options{Registry: must(dbviewer.NewRegistry(drivers...)), Parser: policyOnlyParser{}, Secrets: secrets.NewFileStore(t.TempDir())}))
	return newPolicy(store, service), store, service, connection
}
func ptr[T any](value T) *T { return &value }
func user(store *state.Store, id string) identity.User {
	return must(identity.New(store).Get(context.Background(), id))
}
func hasKind(t *testing.T, e error, kind core.Kind) {
	t.Helper()
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != kind {
		t.Fatal(e, kind)
	}
}
func TestLegacyHTTPRoleUsesWorkspaceAndGlobalDatabaseGrant(t *testing.T) {
	p, store, _, c := fixture(t)
	ctx := context.Background()
	ok(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Viewer))
	hasKind(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Editor), core.Forbidden)
	c.WorkspaceID = nil
	ok(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Viewer))
	hasKind(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Editor), core.Forbidden)
	_, e := store.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='bob' AND feature='database'`)
	ok(t, e)
	ok(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Editor))
}
func TestEnforcedHTTPRoleLowersToViewerButHidesUnknownOrDisabled(t *testing.T) {
	p, store, _, c := fixture(t)
	ctx := context.Background()
	repo := access.NewResourceAccessRepo(store)
	_, e := repo.PutPolicy(ctx, access.AccessPolicy{Kind: access.Connection, ResourceID: c.ID, Mode: access.Enforced, Rules: []access.AccessRule{{ID: "visible", SubjectKind: access.SubjectUser, SubjectID: "bob", Effect: access.Allow, Operations: []string{"discover"}}}}, 0, access.AccessActor{RealUserID: "root"})
	ok(t, e)
	ok(t, p.connectionRole(ctx, user(store, "bob"), c, auth.Editor))
	hasKind(t, p.connectionRole(ctx, user(store, "alice"), c, auth.Viewer), core.NotFound)
	cached := user(store, "bob")
	_, e = store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`)
	ok(t, e)
	hasKind(t, p.connectionRole(ctx, cached, c, auth.Viewer), core.Forbidden)
}
func TestRecordOwnershipIsRootOwnerOrWorkspaceAdmin(t *testing.T) {
	p, store, _, _ := fixture(t)
	ctx := context.Background()
	ok(t, p.ownerOrAdmin(ctx, user(store, "alice"), "alice", "w"))
	ok(t, p.ownerOrAdmin(ctx, user(store, "root"), "alice", "w"))
	hasKind(t, p.ownerOrAdmin(ctx, user(store, "bob"), "alice", "w"), core.Forbidden)
	_, e := store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='bob'`)
	ok(t, e)
	ok(t, p.ownerOrAdmin(ctx, user(store, "bob"), "alice", "w"))
}
