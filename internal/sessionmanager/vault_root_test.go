package sessionmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/sandbox"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

type vaultRootGranter interface {
	VaultRootContext(context.Context, *vault.Engine, string, int64, string) (context.Context, func(), error)
}

func vaultGrantAPI(t *testing.T, m *Manager) vaultRootGranter {
	t.Helper()
	g, ok := any(m).(vaultRootGranter)
	if !ok {
		t.Fatal("typed actual-Vault root authority missing")
	}
	return g
}
func vaultRootFixture(t *testing.T) (*Manager, *vault.Engine, workspaces.Workspace, int64, string) {
	t.Helper()
	m, _, _, ws := fixture(t)
	v, e := vault.New(context.Background(), m.repo.Pool(), vault.Options{DisableWatch: true, Home: &m.options.Home})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(v.Close)
	root := m.options.DataDir + "/vault/registered"
	if e = os.MkdirAll(root, 0755); e != nil {
		t.Fatal(e)
	}
	id, e := v.Store().CreateVault(context.Background(), ws.ID, "registered", root, false)
	if e != nil {
		t.Fatal(e)
	}
	return m, v, ws, id, root
}
func vaultRootSQL(t *testing.T, m *Manager, q string, args ...any) {
	t.Helper()
	e := m.repo.Pool().WithWrite(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e })
	if e != nil {
		t.Fatal(e)
	}
}
func TestVaultRootAuthorityOnlyRegisteredExactScopedOwnedAndRevocable(t *testing.T) {
	t.Parallel()
	m, v, ws, id, root := vaultRootFixture(t)
	ctx := context.Background()
	if e := m.checkLaunchPolicies(ctx, sessionmodel.Agent, ws, root, nil); e == nil {
		t.Fatal("unguarded data root")
	}
	g := vaultGrantAPI(t, m)
	granted, release, e := g.VaultRootContext(ctx, v, ws.ID, id, root)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, root, nil); e != nil {
		t.Fatal(e)
	}
	for _, other := range []string{filepath.Dir(root), root + "/child", m.options.DataDir + "/sessions"} {
		if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, other, nil); e == nil {
			t.Fatal("unrelated root admitted", other)
		}
	}
	otherWS := ws
	otherWS.ID = "other"
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, otherWS, root, nil); e == nil {
		t.Fatal("foreign workspace")
	}
	foreign := New(m.repo, m.events, m.providers, m.options)
	if e = foreign.checkLaunchPolicies(granted, sessionmodel.Agent, ws, root, nil); e == nil {
		t.Fatal("foreign manager")
	}
	meta := map[string]json.RawMessage{"source": json.RawMessage(`"vault-docs"`), "vault_root": json.RawMessage(`"` + root + `"`), "vault_id": json.RawMessage(`1`)}
	if e = m.checkLaunchPolicies(ctx, sessionmodel.Agent, ws, root, meta); e == nil {
		t.Fatal("metadata minted root grant")
	}
	release()
	release()
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, root, nil); e == nil {
		t.Fatal("released grant")
	}
}
func TestVaultRootAuthorityRevalidatesRegistrationAndDirectoryIdentity(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"raw-root", "workspace-registration", "deleted", "inode", "symlink-target"} {
		t.Run(kind, func(t *testing.T) {
			m, v, ws, id, root := vaultRootFixture(t)
			g := vaultGrantAPI(t, m)
			granted, release, e := g.VaultRootContext(context.Background(), v, ws.ID, id, root)
			if e != nil {
				t.Fatal(e)
			}
			defer release()
			switch kind {
			case "raw-root":
				vaultRootSQL(t, m, "UPDATE vaults SET root_path=? WHERE id=?", root+"/.", id)
			case "workspace-registration":
				vaultRootSQL(t, m, "INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('other','Other',?,'now')", t.TempDir())
				vaultRootSQL(t, m, "UPDATE vaults SET ws_id='other' WHERE id=?", id)
			case "deleted":
				if e = v.Store().DeleteVault(context.Background(), id); e != nil {
					t.Fatal(e)
				}
			case "inode":
				if e = os.Rename(root, root+"-old"); e != nil {
					t.Fatal(e)
				}
				if e = os.Mkdir(root, 0755); e != nil {
					t.Fatal(e)
				}
			case "symlink-target":
				if e = os.Rename(root, root+"-old"); e != nil {
					t.Fatal(e)
				}
				target := t.TempDir()
				if e = os.Symlink(target, root); e != nil {
					t.Fatal(e)
				}
			}
			if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, root, nil); e == nil {
				t.Fatal("stale grant accepted", kind)
			}
		})
	}
}
func TestVaultRootAuthorityRejectsForeignMissingInvalidAndCancelledGrants(t *testing.T) {
	t.Parallel()
	m, v, ws, id, root := vaultRootFixture(t)
	g := vaultGrantAPI(t, m)
	other, _, _, _, _ := vaultRootFixture(t)
	foreign, e := vault.New(context.Background(), other.repo.Pool(), vault.Options{DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, q := range []struct {
		ctx       context.Context
		engine    *vault.Engine
		workspace string
		id        int64
		cwd       string
	}{{context.Background(), foreign, ws.ID, id, root}, {context.Background(), nil, ws.ID, id, root}, {context.Background(), &vault.Engine{}, ws.ID, id, root}, {context.Background(), v, ws.ID, id + 999, root}, {context.Background(), v, ws.ID, id, filepath.Dir(root)}, {cancelled, v, ws.ID, id, root}, {context.Background(), v, "", id, root}, {nil, v, ws.ID, id, root}} {
		got, release, e := g.VaultRootContext(q.ctx, q.engine, q.workspace, q.id, q.cwd)
		if release != nil {
			release()
		}
		if e == nil || got != nil {
			t.Fatal("invalid grant accepted", q.id, q.cwd, e)
		}
	}
	v.Close()
	got, release, e := g.VaultRootContext(context.Background(), v, ws.ID, id, root)
	if release != nil {
		release()
	}
	if e == nil || got != nil {
		t.Fatal("closed Vault accepted")
	}
}
func TestVaultRootAuthorityPreservesRawSymlinkDotDotAndGlobalVaultScope(t *testing.T) {
	t.Parallel()
	m, v, ws, id, root := vaultRootFixture(t)
	base := filepath.Dir(root)
	if e := os.MkdirAll(base+"/real/child", 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(base+"/real/child", base+"/alias"); e != nil {
		t.Fatal(e)
	}
	raw := base + "/alias/../actual"
	actual := base + "/real/actual"
	if e := os.MkdirAll(actual, 0755); e != nil {
		t.Fatal(e)
	}
	vaultRootSQL(t, m, "UPDATE vaults SET root_path=? WHERE id=?", raw, id)
	g := vaultGrantAPI(t, m)
	globalWS := ws
	globalWS.ID = "global-caller"
	granted, release, e := g.VaultRootContext(context.Background(), v, globalWS.ID, id, raw)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	for _, cwd := range []string{raw, actual} {
		if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, globalWS, cwd, nil); e != nil {
			t.Fatal(cwd, e)
		}
	}
	cancelled, cancel := context.WithCancel(granted)
	cancel()
	if e = m.checkLaunchPolicies(cancelled, sessionmodel.Agent, globalWS, raw, nil); e == nil {
		t.Fatal("cancelled grant")
	}
	if why := sandbox.UnsafeSessionCWD(actual, m.options.Home, m.options.DataDir); why == nil {
		t.Fatal("fixture root wasn't guarded")
	}
}

func TestVaultRootAuthoritySandboxOnlyReallowsTheAuthenticatedRoot(t *testing.T) {
	t.Parallel()
	m, v, ws, id, root := vaultRootFixture(t)
	g := vaultGrantAPI(t, m)
	granted, release, e := g.VaultRootContext(context.Background(), v, ws.ID, id, root)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	type extraRootProvider interface {
		sandboxExtraRoots(context.Context, sessionmodel.Session) []string
	}
	provider, ok := any(m).(extraRootProvider)
	if !ok {
		t.Fatal("sandbox extra-root authentication seam missing")
	}
	row := sessionmodel.Session{Kind: sessionmodel.Agent, WorkspaceID: ws.ID, CWD: root}
	extra := provider.sandboxExtraRoots(granted, row)
	if len(extra) != 1 {
		t.Fatal(extra)
	}
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil || extra[0] != canonical {
		t.Fatal(extra, e)
	}
	p := sandbox.ForAgent(root, m.options.Home, m.options.DataDir, extra, sandbox.Full)
	profile := p.ToSBPL()
	if !strings.Contains(profile, `(allow file-write* (subpath "`+canonical+`"))`) {
		t.Fatal("authenticated root absent from sandbox profile", profile)
	}
	if len(provider.sandboxExtraRoots(context.Background(), row)) != 0 {
		t.Fatal("ambient extra root")
	}
	release()
	if len(provider.sandboxExtraRoots(granted, row)) != 0 {
		t.Fatal("revoked extra root")
	}
}

func TestVaultRootAuthorityRejectsUninitializedSharedStoreBeforeMetadataRead(t *testing.T) {
	t.Parallel()
	empty := &state.Store{}
	m := &Manager{repo: sessionsrepo.New(empty)}
	v, e := vault.New(context.Background(), empty, vault.Options{DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	defer v.Close()
	got, release, e := vaultGrantAPI(t, m).VaultRootContext(context.Background(), v, "workspace", 1, t.TempDir())
	if release != nil {
		release()
	}
	if got != nil || e == nil {
		t.Fatal("uninitialized shared store accepted")
	}
}
