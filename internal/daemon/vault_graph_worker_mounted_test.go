package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/vault"
)

type vaultGraphProjectionLog struct{ accepted atomic.Int32 }

func (l *vaultGraphProjectionLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Vault graph worker projected saved index")) {
		l.accepted.Add(1)
	}
	return len(p), nil
}

func TestMountedInstalledVaultSavedGraphRC19(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("pinned installed Vault worker is Darwin arm64")
	}
	const root = "/private/tmp/otto-git-rc6-lazy-wip-repack.405e2982/generated/active"
	const version = "v0.9.5-rc.19"
	const workerSHA = "f0a5452216409bb7517b34bce423720459be490b6783675deceefdb26e45b082"
	if actual, ok := verifiedActiveFirstPartyVersion(root, "vault"); !ok || actual != version {
		t.Fatal("pinned installed Vault release is unavailable")
	}
	if err := verifyCanonicalRegularDigest(filepath.Join(root, "vault", "versions", version,
		"otto-plugin-vault-darwin-arm64"), workerSHA, firstPartyMaxBinaryBytes); err != nil {
		t.Fatal("pinned installed Vault worker changed", err)
	}

	ctx := context.Background()
	profile, notes := t.TempDir(), t.TempDir()
	db := filepath.Join(profile, "otto.db")
	ledger := seedMCPReleaseProfile(t, db, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('root','root','disabled','Root',1,'2025-12-01T00:00:00Z'),
			 ('viewer','viewer','disabled','Viewer',0,'2025-12-01T00:00:00Z'),
			 ('other','other','disabled','Outside',0,'2025-12-01T00:00:00Z')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('saved','Saved',?,'2025-12-01T00:00:00Z')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('saved','viewer','viewer')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('viewer','product','view'),('other','product','view')`,
			`INSERT INTO vaults(id,ws_id,name,root_path,okf,created_at) VALUES(7,'saved','Saved Vault',?,1,'2025-12-01T00:00:00Z')`,
		} {
			var args []any
			if bytes.Contains([]byte(stmt), []byte("?")) {
				args = []any{notes}
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return err
			}
		}
		return nil
	})
	lock, err := acquireProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	store, err := state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := map[string]string{}
	for _, name := range []string{"root", "viewer", "other"} {
		token, err := auth.New(store).Issue(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		tokens[name] = token
	}

	const base = "/api/v1/workspaces/saved/vault/vaults/7"
	const full = "/graph?mode=full&tags=true&ghosts=true&reserved=true&orphans=false"
	const budget = full + "&edge_budget=1"
	const local = "/graph?mode=local&path=team%2Fsource.md&depth=1"
	builtin := map[string][]byte{}
	for _, arm := range []struct {
		name, selection, toggle string
		want                    int32
	}{
		{"built-in", root, "0", 0},
		{"installed", root, "1", 1},
		{"absent", filepath.Join(profile, "absent"), "1", 0},
	} {
		t.Run(arm.name, func(t *testing.T) {
			opts := privateFixtureBootOptions(t)
			opts.apiOrigin = "http://127.0.0.1:1"
			opts.Secrets = secrets.NewFileStore(t.TempDir())
			opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+arm.selection,
				"OTTO_ENABLE_INSTALLED_VAULT="+arm.toggle)
			log := &vaultGraphProjectionLog{}
			opts.Logger = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
			app, err := newApplication(ctx, store, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			if arm.name == "built-in" {
				for _, note := range []struct{ name, raw string }{
					{"team/source.md", "---\ntype: Procedure\ntags: [work]\n---\n# Source\n[Target](target.md#Details) [[target]]"},
					{"team/target.md", "---\ntitle: Cible été\ntype: procedure\n---\n# Target\n## Details\n[[missing]] #work"},
					{"team/orphan.md", "# Unlinked"},
					{"index.md", "# Index\n[[team/source]]"},
				} {
					body, err := json.Marshal(map[string]any{"path": note.name, "content": note.raw, "if_hash": ""})
					if err != nil {
						t.Fatal(err)
					}
					status(t, call(t, app.handler, http.MethodPut, base+"/note", string(body), tokens["root"], nil), 200)
				}
			}
			status(t, call(t, app.handler, http.MethodPost, base+"/rescan", "", tokens["root"], nil), 200)
			status(t, call(t, app.handler, http.MethodGet, base+full, "", "", nil), 401)
			status(t, call(t, app.handler, http.MethodGet, base+full, "", tokens["other"], nil), 403)
			if log.accepted.Load() != 0 {
				t.Fatal("unscoped graph opened the installed projector")
			}
			graph := func(path string) *vault.GraphPayload {
				t.Helper()
				w := call(t, app.handler, http.MethodGet, base+path, "", tokens["viewer"], nil)
				status(t, w, 200)
				if prior := builtin[path]; prior == nil {
					builtin[path] = append([]byte{}, w.Body.Bytes()...)
				} else if !bytes.Equal(prior, w.Body.Bytes()) {
					t.Fatalf("saved graph wire differs from prior Go route for %s", path)
				}
				var result vault.GraphPayload
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				return &result
			}
			g := graph(full)
			if log.accepted.Load() != arm.want || len(g.Paths) != 5 || g.Paths[0] != "index.md" ||
				g.Paths[1] != "team/source.md" || g.Paths[2] != "team/target.md" || g.Titles[2] != "Cible été" ||
				g.Paths[3] != "ghost:missing" || g.Paths[4] != "tag:work" || g.Truncated {
				t.Fatalf("graph nodes %v, installed outcomes %d", g.Paths, log.accepted.Load())
			}
			graph(full) // same cached generation
			if !graph(budget).Truncated {
				t.Fatal("native graph did not retain its edge budget behavior")
			}
			graph(local)
			if log.accepted.Load() != arm.want {
				t.Fatal("cache hit, truncating or local graph unexpectedly invoked installed worker")
			}
		})
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("graph changed the preceding release migration ledger")
	}
}
