package adoptionqualify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/adoption"
	"otto/internal/rbac"
	"otto/internal/state/testfixture"

	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf16"

	_ "github.com/mattn/go-sqlite3"
)

type fixtureState struct {
	input SnapshotInputs
	tree  map[string]string
}

func hashBytes(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func put(t *testing.T, path string, v any) adoption.PinnedFile {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	return adoption.PinnedFile{Path: path, SHA256: hashBytes(b)}
}
func tree(t *testing.T, path string) map[string]string {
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
		r[relative] = fmt.Sprintf("%s:%o", hashBytes(read(t, p)), info.Mode().Perm())
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func assertTree(t *testing.T, f fixtureState) {
	t.Helper()
	a, _ := json.Marshal(f.tree)
	b, _ := json.Marshal(tree(t, filepath.Dir(f.input.Database)))
	if !bytes.Equal(a, b) {
		t.Fatal("qualification changed copied source or created a transient sidecar")
	}
}
func sourceRegistry(t *testing.T) map[string]any {
	t.Helper()
	registry, err := testfixture.Source196Registry(filepath.Join("..", "state"))
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// historicalFixtureDatabase creates a genuine historical source profile. Normal state.Open
// applies the host's newest registry, which must not be mislabeled as source196.
// Only the independently pinned source registry authorizes DDL and ledger rows.
func historicalFixtureDatabase(t *testing.T, database string, registry map[string]any) *sql.DB {
	t.Helper()
	db, err := testfixture.CreateSource196(context.Background(), filepath.Join("..", "state"), database, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	assertHistoricalFixtureDatabase(t, db)
	return db
}

// openHistoricalFixtureDatabase reopens only the already-created synthetic source.
// It deliberately performs no host bootstrap or migration discovery.
func openHistoricalFixtureDatabase(t *testing.T, database string) *sql.DB {
	t.Helper()
	db, err := testfixture.OpenSource196(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func assertHistoricalFixtureDatabase(t *testing.T, db *sql.DB) {
	t.Helper()
	var err error
	var count, version, bindings int
	if err = db.QueryRow(`SELECT count(*),max(version) FROM _sqlx_migrations`).Scan(&count, &version); err != nil || count != 195 || version != 196 {
		t.Fatal("fixture is not the actual legacy source196 ledger", count, version, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='channel_conversation_bindings'`).Scan(&bindings); err != nil || bindings != 0 {
		t.Fatal("host-only channel197 schema leaked into historical source fixture", err)
	}
	raw, err := json.Marshal(sourceRegistry(t))
	if err != nil {
		t.Fatal(err)
	}
	var registry frozenRegistry
	if err = json.Unmarshal(raw, &registry); err != nil {
		t.Fatal(err)
	}
	expected, err := validateRegistry(registry)
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyLedger(context.Background(), db, expected); err != nil {
		t.Fatal("historical source ledger description/success/checksum changed", err)
	}

}

func fixture(t *testing.T) fixtureState {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	database := filepath.Join(root, "otto.db")
	frozenSourceRegistry := sourceRegistry(t)
	db := historicalFixtureDatabase(t, database, frozenSourceRegistry)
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
	schemaJSON := historicalJSON(t, schema)
	countsJSON := historicalJSON(t, counts)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	dbSHA := hashBytes(read(t, database))
	manifest := put(t, filepath.Join(root, "migration-manifest.json"), map[string]any{"format_version": 1, "mode": "snapshot", "snapshot_at_unix": 1, "validation_only": true, "ready_for_adoption": false, "database": map[string]any{"sha256": dbSHA, "schema_sha256": hashBytes(schemaJSON), "table_rows": counts, "sqlx_schema_version": 196, "integrity": "ok"}})
	registry := put(t, filepath.Join(root, "frozen-registry.json"), frozenSourceRegistry)
	var total int64
	for _, n := range counts {
		total += n
	}
	report := put(t, filepath.Join(root, "independent-metadata.json"), map[string]any{"applied_migrations": 195, "schema_version": 196, "foreign_key_violations": 0, "tables": len(counts), "schema_objects": len(schema), "rows": total, "database_sha256": dbSHA, "schema_sha256": hashBytes(schemaJSON), "table_counts_sha256": hashBytes(countsJSON), "manifest_sha256": manifest.SHA256, "registry_sha256": registry.SHA256, "scope": "Inactive copied profile metadata only", "snapshot_still_validation_only": true, "process_argument_matches": 0, "open_database_owner_matches": 0, "credential_semantics_verified": false, "application_adoption_verified": false})
	if e = os.WriteFile(filepath.Join(root, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte(`{"validation_only":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	in := SnapshotInputs{Generation: strings.Repeat("a", 64), Database: database, Manifest: manifest, MetadataReport: report, Registry: registry}
	return fixtureState{in, tree(t, root)}
}
func verify(t *testing.T, f fixtureState) *Snapshot {
	t.Helper()
	s, e := VerifyMetadata(context.Background(), f.input)
	if e != nil {
		t.Fatalf("actual report/DB adapter unavailable: %v", e)
	}
	if s == nil {
		t.Fatal("nil verified snapshot")
	}
	return s
}
func object(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var o map[string]any
	if e := json.Unmarshal(raw, &o); e != nil {
		t.Fatal(e)
	}
	return o
}
func TestHistoricalReportDerivesOnlyExactCopiedMetadataProof(t *testing.T) {
	f := fixture(t)
	s := verify(t, f)
	o := object(t, s.NormalizedMetadata())
	if o["passed"] != true || o["generation"] != f.input.Generation || o["database_sha256"] != s.DatabaseSHA256() || o["manifest_sha256"] != f.input.Manifest.SHA256 {
		t.Fatal("normalized metadata lost exact evidence binding")
	}
	for _, field := range []string{"final_freshness_verified", "credential_semantics_verified", "application_adoption_verified"} {
		if o[field] != false {
			t.Fatal("historical metadata promoted to live/final/credential certification")
		}
	}
	if s.ProfileDirectory() != filepath.Dir(f.input.Database) || s.ProfileIdentity().Device == 0 || s.ProfileIdentity().Inode == 0 {
		t.Fatal("snapshot lost canonical copied profile ownership")
	}
	assertTree(t, f)
}
func TestPinnedReportAndRegistryFailuresNeverMintSnapshot(t *testing.T) {
	for _, kind := range []string{"report-pin", "registry-pin", "report-db", "missing-fk", "report-credentials-promotion", "registry-checksum", "nonempty-wal"} {
		t.Run(kind, func(t *testing.T) {
			f := fixture(t)
			switch kind {
			case "report-pin":
				f.input.MetadataReport.SHA256 = strings.Repeat("0", 64)
			case "registry-pin":
				f.input.Registry.SHA256 = strings.Repeat("0", 64)
			case "report-db", "missing-fk", "report-credentials-promotion":
				o := object(t, read(t, f.input.MetadataReport.Path))
				if kind == "report-db" {
					o["database_sha256"] = strings.Repeat("0", 64)
				} else if kind == "missing-fk" {
					delete(o, "foreign_key_violations")
				} else {
					o["credential_semantics_verified"] = true
				}
				f.input.MetadataReport = put(t, f.input.MetadataReport.Path, o)
			case "registry-checksum":
				o := object(t, read(t, f.input.Registry.Path))
				o["migrations"].([]any)[0].(map[string]any)["sha384"] = strings.Repeat("0", 96)
				f.input.Registry = put(t, f.input.Registry.Path, o)
				r := object(t, read(t, f.input.MetadataReport.Path))
				r["registry_sha256"] = f.input.Registry.SHA256
				f.input.MetadataReport = put(t, f.input.MetadataReport.Path, r)
			case "nonempty-wal":
				if e := os.WriteFile(f.input.Database+"-wal", []byte("synthetic pending WAL"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := VerifyMetadata(context.Background(), f.input); e == nil {
				t.Fatal("unverified evidence minted copied snapshot")
			}
		})
	}
}
func TestImmutableWALHeaderCopyAndReadOnlyCallbackHaveNoSideEffects(t *testing.T) {
	f := fixture(t)
	s := verify(t, f)
	var observed int
	if e := s.WithReadOnly(context.Background(), func(db *sql.DB) error {
		assertTree(t, f)
		outside := filepath.Join(t.TempDir(), "must-not-be-created.db")
		if _, e := db.Exec("ATTACH DATABASE ? AS forbidden", outside); e == nil {
			return fmt.Errorf("read-only callback accepted another database")
		}
		if _, e := os.Lstat(outside); !os.IsNotExist(e) {
			return fmt.Errorf("callback created attached database")
		}
		assertTree(t, f)
		if _, e := db.Exec(`UPDATE settings SET value_json='false'`); e == nil {
			return fmt.Errorf("read-only callback accepted write")
		}
		return db.QueryRow(`SELECT count(*) FROM users`).Scan(&observed)
	}); e != nil {
		t.Fatal(e)
	}
	if observed != 3 {
		t.Fatal("callback did not read actual copied database")
	}
	assertTree(t, f)
}
func TestAuthorityUsesActualCopiedRelationshipsAndVisibility(t *testing.T) {
	f := fixture(t)
	s := verify(t, f)
	raw, e := s.Authority(context.Background(), NativeSelection{Windows: []string{"main", "w2"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"})
	if e != nil {
		t.Fatal(e)
	}
	o := object(t, raw)
	if o["generation"] != f.input.Generation || o["source_api_origin"] != "http://127.0.0.1:7700" {
		t.Fatal("authority lost selected generation/origins")
	}
	for _, poison := range []string{"never-output-plaintext", "never-output-query-text", "synthetic-adapter-only-password", "$argon2"} {
		if bytes.Contains(raw, []byte(poison)) {
			t.Fatal("authority exposed credential/document/query payload")
		}
	}
	stringsAt := func(key, user string) []string {
		v := o[key].(map[string]any)[user].([]any)
		out := []string{}
		for _, x := range v {
			out = append(out, x.(string))
		}
		sort.Strings(out)
		return out
	}
	a := stringsAt("user_connections", "alice")
	if strings.Join(a, ",") != "c-alice" {
		t.Fatal("authority replaced source private-owner/workspace permissions")
	}
	if strings.Join(stringsAt("user_connections", "root"), ",") != "c-alice,c-bob,c-global" {
		t.Fatal("root lost source visibility")
	}
	if o["session_workspaces"].(map[string]any)["s1"] != "w1" || o["request_workspaces"].(map[string]any)["req1"] != "w1" || o["doc_scopes"].(map[string]any)["dg"] != "global" {
		t.Fatal("authority relationships came from drafts rather than copied metadata")
	}
	paths := stringsAt("vault_paths", "1")
	if strings.Join(paths, ",") != "asset.png,note.md" {
		t.Fatal("vault authority lost actual indexed notes/attachments")
	}
	ids := o["ids"].(map[string]any)
	for key, want := range map[string]string{"saved_queries": "q1", "db_dashboards": "dash1"} {
		if ids[key].([]any)[0] != want {
			t.Fatal("source DB identity family omitted")
		}
	}
	assertTree(t, f)
}
func TestAuthorityRefusesChangedDatabaseAndNeverGuessesSelectionBindings(t *testing.T) {
	f := fixture(t)
	s := verify(t, f)
	if e := os.WriteFile(f.input.Database, []byte("synthetic changed generation"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Authority(context.Background(), NativeSelection{Windows: []string{"main"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"}); e == nil {
		t.Fatal("stale snapshot authority certified changed copied database")
	}
}

// This fixture models the existing Python report wire format, rather than
// Go's HTML-escaped default encoding. It is a producer, not an oracle copied
// from the applied DB ledger or an assertion against adapter implementation.
func historicalJSON(t *testing.T, v any) []byte {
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
