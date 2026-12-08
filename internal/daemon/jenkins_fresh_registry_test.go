package daemon

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"otto/internal/secrets"
	"otto/internal/state"
)

func TestMountedJenkinsFreshRegistryReopensSavedController(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "fresh-ci.db")
	home, plugins := t.TempDir(), t.TempDir()
	const id = "01M93TV93P8HM2QKG2Z3G8F0E2"
	const ref = "jenkins-fresh-profile-reference"
	secretStore := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := secretStore.Put(ref, "synthetic-fresh-profile-secret"); err != nil {
		t.Fatal(err)
	}
	open := func(t *testing.T) *bootFixture {
		t.Helper()
		store, err := state.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		options := privateFixtureFacts(t)
		options.Home = func() (string, bool) { return home, true }
		options.Kubernetes = privateKubernetesAdapters(t, options.Home)
		options.Usage = privateUsageAdapters(options.Home)
		options.Secrets = secretStore
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+plugins)
		socket, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = socket.Close() })
		options.apiOrigin = "http://" + socket.Addr().String()
		app, err := newApplication(ctx, store, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return &bootFixture{app, store, options}
	}
	var token, ledger string
	if !t.Run("first-use-empty", func(t *testing.T) {
		f := open(t)
		_, token = seedAccount(t, f, "fixture-ci-fresh-owner", true)
		blank := call(t, f.app.handler, "GET", jenkinsControllersRoute, "", token, nil)
		status(t, blank, http.StatusOK)
		requireJenkinsWire(t, blank, "[]")
		// Saved rows normally come from an import or controller setup. Seed
		// through real migrated SQLite, leaving the database defaults in charge.
		if _, err := f.store.Writer.ExecContext(ctx, `
			INSERT INTO jenkins_controllers(id,name,url,username,secret_ref,created_at,updated_at)
			VALUES (?,?,?,'fixture-ci',?,'2026-12-06T11:15:00Z','2026-12-06T11:15:00Z')`,
			id, "Fresh fixture", "https://ci-fixture.invalid/jenkins/", ref); err != nil {
			t.Fatal(err)
		}
		ledger = mcpReleaseLedgerWitness(t, f.store.Reader)
	}) {
		return
	}
	t.Run("persisted-reopen", func(t *testing.T) {
		f := open(t)
		const want = `{"id":"` + id + `","name":"Fresh fixture","url":"https://ci-fixture.invalid/jenkins/","username":"fixture-ci","has_token":true,"environment":"dev","allow_private":false,"created_at":"2026-12-06T11:15:00Z","updated_at":"2026-12-06T11:15:00Z"}`
		list := call(t, f.app.handler, "GET", jenkinsControllersRoute, "", token, nil)
		status(t, list, http.StatusOK)
		requireJenkinsWire(t, list, "["+want+"]")
		reopened := call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+id, "", token, nil)
		status(t, reopened, http.StatusOK)
		requireJenkinsWire(t, reopened, want)
		_, outsider := seedAccount(t, f, "fixture-ci-fresh-denied", false)
		status(t, call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+id, "", outsider, nil), http.StatusForbidden)
		if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
			t.Fatal("Jenkins registry reopen modified the fresh SQLite migration ledger")
		}
		var storedRef string
		if err := f.store.Reader.QueryRowContext(ctx, "SELECT secret_ref FROM jenkins_controllers WHERE id=?", id).Scan(&storedRef); err != nil || storedRef != ref {
			t.Fatal("the saved controller's credential reference did not survive reopen")
		}
		if secretStore.reads.Load() != 0 {
			t.Fatal("saved controller metadata resolved a Jenkins credential")
		}
	})
}
