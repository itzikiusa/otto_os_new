package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/state"
)

func TestMountedIDENamedProjectsList(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "preceding-ide.db")
	ledger := seedMCPReleaseProfile(t, path, func(*sql.Tx) error { return nil })
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := mountIDENamedProjects(t, store, home)
	owner, token := seedAccount(t, f, "named-project-owner", false)
	other, otherToken := seedAccount(t, f, "named-project-other", false)
	root := filepath.Join(home, "שלום project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "2026-11-10T19:00:00.000Z"
	for _, row := range []struct {
		id    string
		owner string
		pin   bool
	}{
		{"first", owner.ID, false}, {"hidden", other.ID, true}, {"pinned", owner.ID, true}, {"second", owner.ID, false},
		{"unowned-without-workspace", "", false},
	} {
		folders, err := json.Marshal([]string{root, root + "/"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Writer.ExecContext(ctx, `
			INSERT INTO ide_named_projects (id, owner_user_id, name, primary_root, folders_json, pinned, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, row.id, row.owner, "مشروع "+row.id, root+"/", string(folders), row.pin, stamp); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/v1/ide/projects"
	status(t, call(t, f.app.handler, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	project := func(id string, pinned bool) ideSavedProject {
		return ideSavedProject{ID: id, Name: "مشروع " + id, PrimaryRoot: root, Folders: []string{root}, Pinned: pinned, UpdatedAt: stamp}
	}
	checkIDENamedProjects(t, f, token, []ideSavedProject{project("pinned", true), project("first", false), project("second", false)})
	checkIDENamedProjects(t, f, otherToken, []ideSavedProject{project("hidden", true)})
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("named IDE project listing changed the preceding migration ledger")
	}
}

func mountIDENamedProjects(t *testing.T, store *state.Store, home string) *bootFixture {
	t.Helper()
	ctx := context.Background()
	options := privateFixtureFacts(t)
	options.Home = func() (string, bool) { return home, true }
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	options.Kubernetes = privateKubernetesAdapters(t, options.Home)
	options.Usage = privateUsageAdapters(options.Home)
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return &bootFixture{app, store, options}
}

func checkIDENamedProjects(t *testing.T, f *bootFixture, token string, want []ideSavedProject) {
	t.Helper()
	res := call(t, f.app.handler, http.MethodGet, "/api/v1/ide/projects", "", token, nil)
	status(t, res, http.StatusOK)
	var body struct{ Projects []ideSavedProject }
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || !reflect.DeepEqual(body.Projects, want) {
		t.Fatalf("response = %s, error = %v, want = %+v", res.Body.String(), err, want)
	}
}

func TestMountedIDENamedProjectsFreshProfileReopensSavedRow(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	root := filepath.Join(home, "שלום project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "new-ide.db")
	open := func(t *testing.T) *bootFixture {
		t.Helper()
		store, err := state.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		return mountIDENamedProjects(t, store, home)
	}
	want := ideSavedProject{
		ID: "fixture-project", Name: "مشروع fixture", PrimaryRoot: root, Folders: []string{root}, Pinned: true,
		UpdatedAt: "2026-11-10T19:00:00.000Z",
	}
	var token, ledger string
	if !t.Run("fresh-empty", func(t *testing.T) {
		f := open(t)
		owner, ownerToken := seedAccount(t, f, "named-project-fresh-owner", false)
		token = ownerToken
		checkIDENamedProjects(t, f, token, []ideSavedProject{})
		folders, err := json.Marshal(want.Folders)
		if err != nil {
			t.Fatal(err)
		}
		// Only the listing is mounted. Seed a row in the real migrated schema.
		if _, err := f.store.Writer.ExecContext(ctx, `
			INSERT INTO ide_named_projects (id, owner_user_id, name, primary_root, folders_json, pinned, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			want.ID, owner.ID, want.Name, want.PrimaryRoot, string(folders), want.Pinned, want.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		ledger = mcpReleaseLedgerWitness(t, f.store.Reader)
	}) {
		return
	}
	t.Run("same-store-reopen", func(t *testing.T) {
		f := open(t)
		checkIDENamedProjects(t, f, token, []ideSavedProject{want})
		_, other := seedAccount(t, f, "named-project-fresh-outsider", false)
		checkIDENamedProjects(t, f, other, []ideSavedProject{})
		if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
			t.Fatal("reopen changed the migration ledger")
		}
	})
}
