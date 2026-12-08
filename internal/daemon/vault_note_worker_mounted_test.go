package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/vault"
)

type vaultNoteProjectionLog struct{ accepted atomic.Int64 }

func (l *vaultNoteProjectionLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Vault note worker projected saved note")) {
		l.accepted.Add(1)
	}
	return len(p), nil
}

func TestMountedVaultSavedReleaseNoteWorkerRC19(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("pinned Vault rc.19 artifact is Darwin arm64")
	}
	const pluginRoot = "/private/tmp/otto-git-rc6-lazy-wip-repack.405e2982/generated/active"
	const version = "v0.9.5-rc.19"
	const artifact = "otto-plugin-vault-darwin-arm64"
	const digest = "f0a5452216409bb7517b34bce423720459be490b6783675deceefdb26e45b082"
	if versionDir, ok := verifiedActiveFirstPartyVersion(pluginRoot, "vault"); !ok || versionDir != version {
		t.Fatal("pinned installed Vault package is unavailable")
	}
	pkgDir := filepath.Join(pluginRoot, "vault", "versions", version)
	if err := verifyCanonicalRegularDigest(filepath.Join(pkgDir, artifact), digest, firstPartyMaxBinaryBytes); err != nil {
		t.Fatal("pinned installed Vault worker digest mismatch", err)
	}

	ctx := context.Background()
	profile, notes := t.TempDir(), t.TempDir()
	path := filepath.Join(profile, "otto.db")
	const prose = "Ordinary operational documentation helps the next teammate continue.\n"
	raw := "---\r\ntitle: Résumé fixture\r\ntype: Procedure\r\ntags: [team]\r\naliases: [Today]\r\n---\r\n" +
		"# Rotation sequence\r\nRead [the guide](target.md#Details) #team #runtime.\r\n\r\n" +
		strings.Repeat(prose, (3*1024*1024+4096)/len(prose))
	notesOnDisk := map[string]string{"source.md": raw, "target.md": "# Target\n## Details\n", "small.md": "# Small\n"}
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO workspaces(id,name,root_path,created_at) VALUES('saved','Saved',?,'2025-12-01T00:00:00Z')", notes); err != nil {
			return err
		}
		for _, stmt := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,created_at)
			  VALUES('reader','reader','disabled','Reader','2025-12-01T00:00:00Z'),
			        ('outside','outside','disabled','Outside','2025-12-01T00:00:00Z')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('saved','reader','viewer')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('reader','product','view'),('outside','product','view')`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO vaults(id,ws_id,name,root_path,okf,created_at)
			VALUES(7,'saved','Saved Vault',?,1,'2025-12-01T00:00:00Z')`, notes); err != nil {
			return err
		}
		for name, content := range notesOnDisk {
			file := filepath.Join(notes, name)
			if err := os.WriteFile(file, []byte(content), 0600); err != nil {
				return err
			}
			info, err := os.Stat(file)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO vault_notes(vault_id,path,title,size,mtime_ns,hash)
				VALUES(7,?,?,?,?,?)`, name, name, info.Size(), info.ModTime().UnixNano(), fmt.Sprintf("%x", sha256.Sum256([]byte(content)))); err != nil {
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
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	authority := auth.New(store)
	reader, err := authority.Issue(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	outside, err := authority.Issue(ctx, "outside")
	if err != nil {
		t.Fatal(err)
	}

	const note = "/api/v1/workspaces/saved/vault/vaults/7/note?path="
	var native []byte
	for _, arm := range []struct {
		name, active, toggle string
		want                 int64
	}{
		{"disabled", pluginRoot, "0", 0},
		{"installed", pluginRoot, "1", 1},
		{"absent", filepath.Join(profile, "missing-edition"), "1", 0},
	} {
		t.Run(arm.name, func(t *testing.T) {
			opts := privateFixtureBootOptions(t)
			opts.apiOrigin = "http://127.0.0.1:1"
			opts.Secrets = secrets.NewFileStore(t.TempDir())
			opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+arm.active,
				"OTTO_ENABLE_INSTALLED_VAULT_NOTE_READ="+arm.toggle)
			log := &vaultNoteProjectionLog{}
			opts.Logger = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
			app, err := newApplication(ctx, store, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			get := func(path, token string, want int) []byte {
				t.Helper()
				w := call(t, app.handler, http.MethodGet, note+path, "", token, nil)
				if w.Code != want {
					t.Fatalf("GET %s returned %d, want %d", path, w.Code, want)
				}
				return w.Body.Bytes()
			}
			get("source.md", "", http.StatusUnauthorized)
			get("source.md", outside, http.StatusForbidden)
			get("missing.md", reader, http.StatusNotFound)
			get("small.md", reader, http.StatusOK)
			if log.accepted.Load() != 0 {
				t.Fatal("unauthorized, missing or below-threshold note reached worker")
			}
			reply := get("source.md", reader, http.StatusOK)
			if log.accepted.Load() != arm.want {
				t.Fatalf("successful installed projections=%d, want %d", log.accepted.Load(), arm.want)
			}
			var opened vault.NoteFull
			if err := json.Unmarshal(reply, &opened); err != nil {
				t.Fatal(err)
			}
			if opened.Raw != raw || opened.Meta.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) ||
				opened.Meta.Title != "Résumé fixture" || opened.Meta.OKFType == nil || *opened.Meta.OKFType != "Procedure" ||
				len(opened.Meta.Headings) != 1 || opened.Meta.Headings[0].Text != "Rotation sequence" ||
				len(opened.Outgoing) != 1 || opened.Outgoing[0].DstPath == nil || *opened.Outgoing[0].DstPath != "target.md" {
				t.Fatal("saved note body, metadata or resolved links differ")
			}
			if native == nil {
				native = append([]byte{}, reply...)
			} else if !bytes.Equal(reply, native) {
				t.Fatal("mounted saved note response differs from built-in parser")
			}
		})
	}
	onDisk, err := os.ReadFile(filepath.Join(notes, "source.md"))
	if err != nil || string(onDisk) != raw {
		t.Fatal("reading changed the original fixture note", err)
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("reading changed preceding release ledger")
	}
}
