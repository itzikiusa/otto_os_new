package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDENamedProjectRootsOnEnvironmentReopen(t *testing.T) {
	for _, profile := range []string{"fresh", "adopted"} {
		t.Run(profile, func(t *testing.T) {
			ctx := context.Background()
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(t.TempDir(), "project-environment.db")
			var store *state.Store
			if profile == "adopted" {
				seedMCPReleaseProfile(t, db, func(*sql.Tx) error { return nil })
				store, err = state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
			} else {
				store, err = state.Open(ctx, db)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			f := mountIDENamedProjects(t, store, home)
			owner, token := seedAccount(t, f, "roots-owner", true)
			peer, peerToken := seedAccount(t, f, "roots-peer", false)

			base := filepath.Join(home, "fixture")
			primary := filepath.Join(base, "primary")
			independent := filepath.Join(base, "env-attachment")
			prior := filepath.Join(base, "old-named-root")
			current := filepath.Join(base, "new-named-root")
			for _, dir := range []string{primary, independent, prior, current} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			repo := workspaces.New(store)
			workspace, err := repo.Create(ctx, "Root projection fixture", base, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.SetMember(ctx, workspace.ID, peer.ID, workspaces.Editor); err != nil {
				t.Fatal(err)
			}
			if err := f.app.grants.SetGrants(ctx, peer.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
				t.Fatal(err)
			}

			encode := func(v any) string {
				t.Helper()
				blob, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				return string(blob)
			}
			oldRoots := encode([]string{independent})
			const storedVars = `[{"key":"TOKEN","secret":true,"secret_ref":"fixture-only"}]`
			key := "local:" + primary
			if _, err := store.Writer.ExecContext(ctx, `INSERT INTO ide_project_environments
				(project_key, root_path, workspace_id, env_vars_json, additional_roots_json) VALUES (?,?,?,?,?)`,
				key, primary, workspace.ID, storedVars, oldRoots); err != nil {
				t.Fatal(err)
			}

			const projects = "/api/v1/ide/projects"
			const environments = "/api/v1/ide/environments"
			query := url.Values{"kind": {"local"}, "root": {primary}, "workspace_id": {workspace.ID}, "mode": {"fast"}}
			read := func(actor string, roots ...any) map[string]any {
				t.Helper()
				response := call(t, f.app.handler, http.MethodGet, environments+"?"+query.Encode(), "", actor, nil)
				status(t, response, http.StatusOK)
				env := jsonBody(t, response)["env"].(map[string]any)
				if !reflect.DeepEqual(env["additional_roots"], roots) {
					t.Fatalf("environment roots = %v, want %v", env["additional_roots"], roots)
				}
				return env
			}
			save := func(folder string) {
				t.Helper()
				body := encode(map[string]any{
					"id": "proj-environment", "name": "Project Environment", "primary_root": primary,
					"folders": []string{primary, folder}, "pinned": true,
				})
				status(t, call(t, f.app.handler, http.MethodPost, projects, body, token, nil), http.StatusOK)
			}

			read(token, independent)
			save(prior)
			save(current)
			// Cold workspace-root reopen asks Environment without a named project ID.
			env := read(token, independent, current)
			read(peerToken, independent)
			env["target"] = map[string]any{"kind": "local", "root": primary, "project_folders": []string{primary, independent, current}}
			env["inherit_shell_env"] = false
			status(t, call(t, f.app.handler, http.MethodPut, environments, encode(env), token, nil), http.StatusOK)
			if env := read(token, independent, current); env["inherit_shell_env"] != false {
				t.Fatal("environment save did not persist the shell opt-out")
			}

			status(t, call(t, f.app.handler, http.MethodDelete, projects+"/proj-environment", "", token, nil), http.StatusOK)
			read(token, independent)
			var roots, vars, workspaceID string
			if err := store.Reader.QueryRowContext(ctx, `SELECT additional_roots_json, env_vars_json, workspace_id
				FROM ide_project_environments WHERE project_key=?`, key).Scan(&roots, &vars, &workspaceID); err != nil {
				t.Fatal(err)
			}
			if roots != oldRoots || vars != storedVars || workspaceID != workspace.ID {
				t.Fatal("named-project lifecycle changed independent environment settings")
			}
		})
	}
}
