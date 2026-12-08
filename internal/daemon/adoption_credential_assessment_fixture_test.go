package daemon

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"otto/internal/adoption"
	"otto/internal/adoptionqualify"
	"otto/internal/rbac"

	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	_ "github.com/mattn/go-sqlite3"
)

type credentialAssessmentFixtureState struct {
	input adoptionqualify.SnapshotInputs
	tree  map[string]string
}

func credentialAssessmentHash(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
func credentialAssessmentRead(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func credentialAssessmentPut(t *testing.T, path string, v any) adoption.PinnedFile {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	return adoption.PinnedFile{Path: path, SHA256: credentialAssessmentHash(b)}
}
func credentialAssessmentTree(t *testing.T, path string) map[string]string {
	t.Helper()
	r := map[string]string{}
	e := filepath.WalkDir(path, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("nonregular synthetic input")
		}
		relative, e := filepath.Rel(path, p)
		if e != nil {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		r[relative] = fmt.Sprintf("%s:%o", credentialAssessmentHash(credentialAssessmentRead(t, p)), info.Mode().Perm())
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func credentialAssessmentAssertTree(t *testing.T, f credentialAssessmentFixtureState) {
	t.Helper()
	a, _ := json.Marshal(f.tree)
	b, _ := json.Marshal(credentialAssessmentTree(t, filepath.Dir(f.input.Database)))
	if !bytes.Equal(a, b) {
		t.Fatal("qualification changed copied source or created a transient sidecar")
	}
}
func credentialAssessmentSourceRegistry(t *testing.T) map[string]any {
	t.Helper()
	root := filepath.Join("..", "state")
	raw := credentialAssessmentRead(t, filepath.Join(root, "testdata/baseline-02a64019-migrations.json"))
	if credentialAssessmentHash(raw) != "605454328d1d403b79e2b3c441c8baf2669650835e496bdb07d37f401080d7f9" {
		t.Fatal("independent source baseline changed")
	}
	var registry map[string]any
	if e := json.Unmarshal(raw, &registry); e != nil {
		t.Fatal(e)
	}
	migrations := registry["migrations"].([]any)
	body := credentialAssessmentRead(t, filepath.Join(root, "migrations/0196_swarm_scope_prompt_editor.sql"))
	sum := sha512.Sum384(body)
	if hex.EncodeToString(sum[:]) != "44c933d81fe3e734599d23f160fb413cabef57589b221e98e561f658cb1bd83528a43c4446d44e0b7510800332b30257" {
		t.Fatal("source append changed")
	}
	registry["migration_count"] = 195
	registry["migrations"] = append(migrations, map[string]any{"version": 196, "file": "0196_swarm_scope_prompt_editor.sql", "sha384": hex.EncodeToString(sum[:])})
	return registry
}

// credentialAssessmentLegacyDatabase creates a genuine historical source profile. Normal state.Open
// applies the host's newest registry, which must not be mislabeled as source196.
// Only the independently pinned source registry authorizes DDL and ledger rows.
func credentialAssessmentLegacyDatabase(t *testing.T, database string, registry map[string]any) *sql.DB {
	t.Helper()
	f, err := os.OpenFile(database, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: database}
	u.RawQuery = "mode=rw&_foreign_keys=on&_txlock=immediate&_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec(`CREATE TABLE _sqlx_migrations (
 version BIGINT PRIMARY KEY,
 description TEXT NOT NULL,
 installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
 success BOOLEAN NOT NULL,
 checksum BLOB NOT NULL,
 execution_time BIGINT NOT NULL
)`); err != nil {
		t.Fatal(err)
	}
	entries := registry["migrations"].([]any)
	if registry["migration_count"] != 195 || len(entries) != 195 {
		t.Fatal("historical source registry count changed")
	}
	for _, raw := range entries {
		entry := raw.(map[string]any)
		file := entry["file"].(string)
		if filepath.Base(file) != file || !strings.HasSuffix(file, ".sql") {
			t.Fatal("invalid historical migration path")
		}
		body := credentialAssessmentRead(t, filepath.Join("..", "state", "migrations", file))
		sum := sha512.Sum384(body)
		if hex.EncodeToString(sum[:]) != entry["sha384"] {
			t.Fatal("historical migration checksum changed", file)
		}
		parts := strings.SplitN(strings.TrimSuffix(file, ".sql"), "_", 2)
		if len(parts) != 2 {
			t.Fatal("invalid historical migration filename")
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(string(body)); err == nil {
			_, err = tx.Exec(`INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,0)`, entry["version"], strings.ReplaceAll(parts[1], "_", " "), sum[:])
		}
		if err != nil {
			_ = tx.Rollback()
			t.Fatal("historical migration failed", file, err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	var count, version, bindings int
	if err = db.QueryRow(`SELECT count(*),max(version) FROM _sqlx_migrations`).Scan(&count, &version); err != nil || count != 195 || version != 196 {
		t.Fatal("fixture is not the actual legacy source196 ledger", count, version, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='channel_conversation_bindings'`).Scan(&bindings); err != nil || bindings != 0 {
		t.Fatal("host-only channel197 schema leaked into historical source fixture", err)
	}
	return db
}

func credentialAssessmentFixture(t *testing.T) credentialAssessmentFixtureState {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	database := filepath.Join(root, "otto.db")
	sourceRegistry := credentialAssessmentSourceRegistry(t)
	db := credentialAssessmentLegacyDatabase(t, database, sourceRegistry)
	hash, e := rbac.HashPassword("synthetic-adapter-only-password")
	if e != nil {
		t.Fatal(e)
	}
	for _, u := range []struct {
		id   string
		root int
	}{{"root", 1}, {"alice", 0}, {"bob", 0}} {
		if _, e = db.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,?,?,?,'2026-01-01T00:00:00Z')`, u.id, u.id, hash, u.id, u.root); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{
		`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w1','one','/synthetic/one','2026-01-01T00:00:00Z'),('w2','two','/synthetic/two','2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w1','alice','viewer'),('w2','bob','viewer')`,
		`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('alice','connections','view'),('bob','connections','view'),('alice','database','view')`,
		`INSERT INTO settings(key,value_json)VALUES('connections.owner_private','true')`,
		`INSERT INTO connections(id,workspace_id,name,kind,params_json,secret_ref,created_by,created_at)VALUES('c-alice','w1','one','ssh','{"password":"never-output-plaintext"}','opaque-fixture-ref','alice','2026-01-01T00:00:00Z'),('c-bob','w2','two','ssh','{}',NULL,'bob','2026-01-01T00:00:00Z'),('c-global',NULL,'global','ssh','{}',NULL,'root','2026-01-01T00:00:00Z')`,
		`DELETE FROM resource_access_policies WHERE resource_kind='connection'`,
		`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at)VALUES('s1','w1','agent','claude','one','exited','/synthetic','alice','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO repos(id,workspace_id,name,path,created_at)VALUES('r1','w1','repo','/synthetic/repo','2026-01-01T00:00:00Z')`,
		`INSERT INTO api_collections(id,workspace_id,name,created_at)VALUES('coll1','w1','collection','2026-01-01T00:00:00Z')`,
		`INSERT INTO api_requests(id,workspace_id,collection_id,name,method,url,created_at,updated_at)VALUES('req1','w1','coll1','request','GET','https://fixture.invalid','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO workbench_docs(id,workspace_id,owner_id,name,content_hash,created_at,updated_at,scope)VALUES('d1','w1','alice','one','unused','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','workspace'),('dg','w1','alice','global','unused','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','global')`,
		`INSERT INTO vaults(id,ws_id,name,root_path,created_at)VALUES(1,'w1','vault','/synthetic/vault','2026-01-01T00:00:00Z')`,
		`INSERT INTO vault_notes(vault_id,path)VALUES(1,'note.md')`,
		`INSERT INTO vault_files(vault_id,path)VALUES(1,'asset.png')`,
		`INSERT INTO db_saved_queries(id,workspace_id,name,statement,created_by,created_at)VALUES('q1','w1','query','never-output-query-text','alice','2026-01-01T00:00:00Z')`,
		`INSERT INTO db_dashboards(id,workspace_id,name,created_by,created_at,updated_at)VALUES('dash1','w1','board','alice','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO broker_clusters(id,workspace_id,name,bootstrap_servers,created_by,created_at)VALUES('k1','w1','one','fixture.invalid:9092','alice','2026-01-01T00:00:00Z'),('kg',NULL,'global','fixture.invalid:9092','root','2026-01-01T00:00:00Z')`,
		`INSERT INTO workflows(id,workspace_id,name,created_by,created_at,updated_at)VALUES('wf1','w1','flow','alice','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal("synthetic schema fixture", e)
		}
	}
	for _, name := range []string{"vault_fts", "memories_fts", "design_search_fts"} {
		if _, e = db.Exec(`CREATE VIRTUAL TABLE ` + name + ` USING fts5(body)`); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(`INSERT INTO ` + name + `(body)VALUES('never-output-fts-document')`); e != nil {
			t.Fatal(e)
		}
	}
	for _, query := range []string{
		`UPDATE api_requests SET auth_json='{"type":"bearer","token":{"$secret":"otto.api.request.req1"}}' WHERE id='req1'`,
		`INSERT INTO api_environments(id,workspace_id,name,variables_json,secret_keys_json,created_at)VALUES('env1','w1','private-environment','{}','["TOKEN"]','2026-01-01T00:00:00Z')`,
	} {
		if _, e = db.Exec(query); e != nil {
			t.Fatal("credential assessment JSON fixture", e)
		}
	}
	schema := [][]any{}
	counts := map[string]int64{}
	rows, e := db.Query(`SELECT type,name,tbl_name,sql FROM sqlite_master ORDER BY type,name`)
	if e != nil {
		t.Fatal(e)
	}
	for rows.Next() {
		var kind, name, table string
		var text sql.NullString
		if e = rows.Scan(&kind, &name, &table, &text); e != nil {
			t.Fatal(e)
		}
		var sqlValue any
		if text.Valid {
			sqlValue = text.String
		}
		schema = append(schema, []any{kind, name, table, sqlValue})
	}
	if e = rows.Close(); e != nil {
		t.Fatal(e)
	}
	for _, r := range schema {
		if r[0] == "table" && !strings.HasPrefix(r[1].(string), "sqlite_") {
			var count int64
			name := r[1].(string)
			if e = db.QueryRow(`SELECT count(*) FROM "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Scan(&count); e != nil {
				t.Fatal(e)
			}
			counts[name] = count
		}
	}
	// SQLite migration SQL in this fixture is ASCII; independent historical
	// report format uses compact JSON arrays and sorted table-count objects.
	schemaJSON := credentialAssessmentHistoricalJSON(t, schema)
	countsJSON := credentialAssessmentHistoricalJSON(t, counts)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	dbSHA := credentialAssessmentHash(credentialAssessmentRead(t, database))
	manifest := credentialAssessmentPut(t, filepath.Join(root, "migration-manifest.json"), map[string]any{"format_version": 1, "mode": "snapshot", "snapshot_at_unix": 1, "validation_only": true, "ready_for_adoption": false, "database": map[string]any{"sha256": dbSHA, "schema_sha256": credentialAssessmentHash(schemaJSON), "table_rows": counts, "sqlx_schema_version": 196, "integrity": "ok"}})
	registry := credentialAssessmentPut(t, filepath.Join(root, "frozen-registry.json"), sourceRegistry)
	var total int64
	for _, n := range counts {
		total += n
	}
	report := credentialAssessmentPut(t, filepath.Join(root, "independent-metadata.json"), map[string]any{"applied_migrations": 195, "schema_version": 196, "foreign_key_violations": 0, "tables": len(counts), "schema_objects": len(schema), "rows": total, "database_sha256": dbSHA, "schema_sha256": credentialAssessmentHash(schemaJSON), "table_counts_sha256": credentialAssessmentHash(countsJSON), "manifest_sha256": manifest.SHA256, "registry_sha256": registry.SHA256, "scope": "Inactive copied profile metadata only", "snapshot_still_validation_only": true, "process_argument_matches": 0, "open_database_owner_matches": 0, "credential_semantics_verified": false, "application_adoption_verified": false})
	if e = os.WriteFile(filepath.Join(root, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	in := adoptionqualify.SnapshotInputs{Generation: strings.Repeat("a", 64), Database: database, Manifest: manifest, MetadataReport: report, Registry: registry}
	return credentialAssessmentFixtureState{in, credentialAssessmentTree(t, root)}
}

func credentialAssessmentHistoricalJSON(t *testing.T, v any) []byte {
	t.Helper()
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(v); e != nil {
		t.Fatal(e)
	}
	var result bytes.Buffer
	for _, r := range strings.TrimSuffix(encoded.String(), "\n") {
		if r <= 126 {
			result.WriteRune(r)
		} else if r <= 0xffff {
			fmt.Fprintf(&result, "\\u%04x", r)
		} else {
			a, b := utf16.EncodeRune(r)
			fmt.Fprintf(&result, "\\u%04x\\u%04x", a, b)
		}
	}
	return result.Bytes()
}
