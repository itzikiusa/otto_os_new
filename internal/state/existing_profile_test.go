package state

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func existingReleaseFixture(t *testing.T) string {
	t.Helper()
	rewrite, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	release, err := releaseMigrations(rewrite)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "otto.db")
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(ledgerSQL); err != nil {
		t.Fatal(err)
	}
	for _, migration := range release {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(string(migration.body)); err != nil {
			tx.Rollback()
			t.Fatalf("predecessor fixture %d: %v", migration.version, err)
		}
		if _, err := tx.Exec("INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,?)",
			migration.version, migration.description, migration.checksum[:], migration.version*17); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`
	INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
	  VALUES('fixture-owner','fixture-owner','test-hash','Owner',1,'2026-12-06T00:00:00Z');
	INSERT INTO workspaces(id,name,root_path,created_at)
	  VALUES('fixture-workspace','Saved','/fixture-owner/repository','2026-12-06T00:00:00Z');
	INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('fixture-workspace','fixture-owner','admin');
	INSERT INTO ide_named_projects(id,owner_user_id,name,primary_root,folders_json,pinned,updated_at)
	  VALUES('fixture-project','fixture-owner','Saved project','/fixture-owner/repository',
	  '["/fixture-owner/repository"]',1,'2026-12-06T00:00:00Z');
	INSERT INTO git_accounts(id,user_id,provider,label,username,token_ref,created_at)
	  VALUES('fixture-git','fixture-owner','github','Git','fixture-owner','git-ref','2026-12-06T00:00:00Z');
	INSERT INTO mcp_servers(id,workspace_id,name,command,secret_ref,created_by,created_at,updated_at)
	  VALUES('fixture-mcp','fixture-workspace','MCP','/nonexistent/test-helper','mcp-ref','fixture-owner',
	  '2026-12-06T00:00:00Z','2026-12-06T00:00:00Z');
	INSERT INTO jenkins_controllers(id,workspace_id,name,url,username,secret_ref,created_by,created_at,updated_at)
	  VALUES('fixture-jenkins','fixture-workspace','Jenkins','https://ci.invalid/','fixture-owner',
	  'jenkins-ref','fixture-owner','2026-12-06T00:00:00Z','2026-12-06T00:00:00Z');
	INSERT INTO workspace_integrations(workspace_id,channel,bot_token_ref,app_token_ref,created_at,updated_at)
	  VALUES('fixture-workspace','slack','channel-bot-ref','channel-app-ref',
	  '2026-12-06T00:00:00Z','2026-12-06T00:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func existingLedgerWitness(t *testing.T, db *sql.DB) string {
	t.Helper()
	var witness string
	if err := db.QueryRow(`SELECT group_concat(row, ';') FROM (
		SELECT json_array(version,description,installed_on,success,hex(checksum),execution_time) AS row
		FROM _sqlx_migrations ORDER BY version
	)`).Scan(&witness); err != nil {
		t.Fatal(err)
	}
	return witness
}

func existingCredentialWitness(t *testing.T, db *sql.DB) string {
	t.Helper()
	var value string
	if err := db.QueryRow(`SELECT json_array(w.root_path,m.role,g.user_id,g.token_ref,s.created_by,s.secret_ref,i.bot_token_ref,i.app_token_ref,j.secret_ref)
		FROM workspaces w
		JOIN workspace_members m ON m.workspace_id=w.id
		JOIN git_accounts g ON g.user_id=m.user_id
		JOIN mcp_servers s ON s.workspace_id=w.id
		JOIN workspace_integrations i ON i.workspace_id=w.id
		JOIN jenkins_controllers j ON j.workspace_id=w.id AND j.id='fixture-jenkins'
		WHERE w.id='fixture-workspace'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestExistingProfileReleaseRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := existingReleaseFixture(t)
	secretsPath := filepath.Join(filepath.Dir(path), "secrets.enc")
	envelope := []byte("opaque fixture-only envelope; state adoption must not read or change this file")
	if err := os.WriteFile(secretsPath, envelope, 0600); err != nil {
		t.Fatal(err)
	}
	source, err := sql.Open("sqlite3", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	originalLedger := existingLedgerWitness(t, source)
	originalRefs := existingCredentialWitness(t, source)
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenExistingProfile(ctx, path, ExistingRewrite); !errors.Is(err, errUnqualifiedExistingProfile) {
		if s != nil {
			s.Close()
		}
		t.Fatalf("Rust release was admitted as rewrite: %v", err)
	}
	goStore, err := OpenExistingProfile(ctx, path, ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	if got := existingLedgerWitness(t, goStore.Reader); got != originalLedger || existingCredentialWitness(t, goStore.Reader) != originalRefs {
		goStore.Close()
		t.Fatal("release ledger, paths, stored references or ownership changed")
	}
	if scalar(t, goStore.Reader, "SELECT count(*) FROM _otto_go_migrations") != 3 {
		t.Fatal("Go extensions missing")
	}
	err = goStore.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE workspaces SET name='Changed by Go' WHERE id='fixture-workspace';
			INSERT INTO channel_conversation_bindings(workspace_id,channel,chat,has_thread,session_id,updated_at)
			VALUES('fixture-workspace','slack','continuity-fixture',0,'absent-session','2026-12-06T00:00:00Z')`)
		return err
	})
	if closeErr := goStore.Close(); err != nil || closeErr != nil {
		t.Fatalf("Go controlled write or close: %v %v", err, closeErr)
	}

	// Reopen under the original release migration set and perform a compatible
	// write. This checks shared SQLite semantics, not execution of a Rust binary.
	rewrite, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	release, err := releaseMigrations(rewrite)
	if err != nil {
		t.Fatal(err)
	}
	older, err := sql.Open("otto_state_sqlite3", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrapWithMigrations(ctx, older, path, release); err != nil {
		older.Close()
		t.Fatal(err)
	}
	if existingLedgerWitness(t, older) != originalLedger || existingCredentialWitness(t, older) != originalRefs ||
		scalar(t, older, "SELECT count(*) FROM workspaces WHERE id='fixture-workspace' AND name='Changed by Go'") != 1 {
		older.Close()
		t.Fatal("rollback lost original data, SQLx identity, or a compatible Go write")
	}
	if _, err := older.Exec("UPDATE git_accounts SET label='After rollback' WHERE id='fixture-git'"); err != nil {
		older.Close()
		t.Fatal(err)
	}
	if err := older.Close(); err != nil {
		t.Fatal(err)
	}

	restart, err := OpenExistingProfile(ctx, path, ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	defer restart.Close()
	if scalar(t, restart.Reader, `SELECT count(*) FROM ide_named_projects
		WHERE id='fixture-project' AND owner_user_id='fixture-owner' AND name='Saved project'
		  AND primary_root='/fixture-owner/repository' AND folders_json='["/fixture-owner/repository"]'
		  AND pinned=1 AND updated_at='2026-12-06T00:00:00Z'`) != 1 ||
		existingLedgerWitness(t, restart.Reader) != originalLedger {
		t.Fatal("adopted named project or release ledger changed")
	}
	if scalar(t, restart.Reader, "SELECT count(*) FROM _otto_go_migrations") != 3 ||
		scalar(t, restart.Reader, "SELECT count(*) FROM channel_conversation_bindings") != 1 ||
		scalar(t, restart.Reader, "SELECT count(*) FROM git_accounts WHERE id='fixture-git' AND label='After rollback'") != 1 {
		t.Fatal("restart damaged separate Go state or compatible rollback write")
	}
	got, err := os.ReadFile(secretsPath)
	if err != nil || !bytes.Equal(got, envelope) {
		t.Fatal("state adoption changed the opaque credentials file")
	}
}

func TestExistingProfileRewritePrefix(t *testing.T) {
	ctx := context.Background()
	for _, last := range []int{196, 197, 198, 199, 232, 260, 265} {
		db, path := historical(t, last)
		if _, err := db.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)
			VALUES('isolated-legacy','Legacy','/isolated/legacy-path','2026-12-06T00:00:00Z');
			INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
				VALUES('isolated-owner','isolated-owner','fixture-only','Fixture',1,'2026-12-06T00:00:00Z');
			INSERT INTO mcp_servers(id,workspace_id,name,command,enabled,managed,secret_ref,created_by,created_at,updated_at)
				VALUES('isolated-mcp','isolated-legacy','Fixture','never-executed',0,1,'isolated-ref','isolated-owner',
					'2026-12-06T00:00:00Z','2026-12-06T00:00:00Z')`); err != nil {
			t.Fatal(err)
		}
		var previousLedger string
		if last >= 232 {
			scope, err := readMigration(releaseMigrationFiles, "release_migrations", "0232_mcp_server_scope.sql")
			if err != nil {
				t.Fatal(err)
			}
			if err := applyMigration(ctx, db, scope); err != nil {
				t.Fatal(err)
			}
			previousLedger = existingLedgerWitness(t, db)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err := OpenExistingProfile(ctx, path, ExistingRelease0710); !errors.Is(err, errUnqualifiedExistingProfile) {
			if s != nil {
				s.Close()
			}
			t.Fatalf("separate rewrite %d admitted as a production release: %v", last, err)
		}
		s, err := OpenExistingProfile(ctx, path, ExistingRewrite)
		if err != nil {
			t.Fatalf("rewrite %d could not reopen: %v", last, err)
		}
		if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations") != 207 ||
			scalar(t, s.Reader, "SELECT count(*) FROM sqlite_schema WHERE name='_otto_go_migrations'") != 0 ||
			scalar(t, s.Reader, "SELECT count(*) FROM workspaces WHERE id='isolated-legacy' AND root_path='/isolated/legacy-path'") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=232") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=260") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM ide_named_projects") != 0 ||
			scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=261") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM jenkins_controllers") != 0 ||
			scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=266 AND success=1") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM ide_run_configs") != 0 ||
			last >= 232 && !strings.HasPrefix(existingLedgerWitness(t, s.Reader), previousLedger+";") ||
			scalar(t, s.Reader, "SELECT count(*) FROM mcp_servers WHERE id='isolated-mcp' AND workspace_id='isolated-legacy' AND enabled=0 AND managed=1 AND all_workspaces=0 AND secret_ref='isolated-ref'") != 1 ||
			scalar(t, s.Reader, "SELECT count(*) FROM mcp_server_workspaces") != 0 {
			s.Close()
			t.Fatalf("rewrite %d was converted or lost existing data", last)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExistingProfileRejectsBeforeWrite(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []struct {
		title, mutation string
	}{
		{"dirty", "UPDATE _sqlx_migrations SET success=0 WHERE version=197"},
		{"different-at-known-version", "UPDATE _sqlx_migrations SET checksum=zeroblob(48) WHERE version=197"},
		{"absent-known-version", "DELETE FROM _sqlx_migrations WHERE version=210"},
		{"unknown-version", "INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(260,'unaccepted',1,zeroblob(48),0)"},
		{"extra-Go-table-without-proof", "CREATE TABLE channel_conversation_bindings(id TEXT)"},
		{"bad-Go-record", "CREATE TABLE _otto_go_migrations(id TEXT,checksum BLOB); INSERT INTO _otto_go_migrations VALUES('unexpected',zeroblob(48))"},
		{"Go-ledger-without-sensitive-constraints", "CREATE VIEW session_native_notices AS SELECT 0 AS nonce"},
	} {
		t.Run(scenario.title, func(t *testing.T) {
			path := existingReleaseFixture(t)
			db, err := sql.Open("sqlite3", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(scenario.mutation); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0640); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if s, err := OpenExistingProfile(ctx, path, ExistingRelease0710); !errors.Is(err, errUnqualifiedExistingProfile) {
				if s != nil {
					s.Close()
				}
				t.Fatalf("wrong admission result: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("admission changed the rejected database")
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0640 {
				t.Fatal("admission changed the rejected file mode")
			}
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("admission created SQLite sidecar %s: %v", suffix, err)
				}
			}
		})
	}
}

func TestExistingProfileRejectsUnqualifiedWAL(t *testing.T) {
	path := existingReleaseFixture(t)
	data := []byte("fixture-sidecar-marker")
	if err := os.WriteFile(path+"-wal", data, 0600); err != nil {
		t.Fatal(err)
	}
	if store, err := OpenExistingProfile(context.Background(), path, ExistingRelease0710); !errors.Is(err, errUnqualifiedExistingProfile) {
		if store != nil {
			store.Close()
		}
		t.Fatalf("unclean offline profile was admitted: %v", err)
	}
	if got, err := os.ReadFile(path + "-wal"); err != nil || !bytes.Equal(got, data) {
		t.Fatal("admission altered input WAL")
	}
}

func TestExistingProfileProvesHistoricalConflict(t *testing.T) {
	ctx := context.Background()
	predecessor := existingReleaseFixture(t)
	original, err := os.ReadFile(predecessor)
	if err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(t.TempDir(), "otto-control.db")
	if err := os.WriteFile(control, original, 0600); err != nil {
		t.Fatal(err)
	}
	res, err := Open(ctx, control)
	if res != nil {
		res.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "migration 197 was previously applied but has been modified") {
		t.Fatalf("unmodified legacy open did not reject the 0197 collision: %v", err)
	}
	after, err := os.ReadFile(predecessor)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatal("causal control mutated the predecessor fixture")
	}
}
