package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func pool(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func decode(s string) any {
	v, e := orderedjson.Decode([]byte(s))
	if e != nil {
		panic(e)
	}
	return v
}
func row(s string) Row {
	o := decode(s).(*orderedjson.Object)
	out := Row{}
	o.Range(func(k string, v any) bool { out[k] = v; return true })
	return out
}
func TestSourceImportedTerminalHistoryKeepsItsStatus(t *testing.T) {
	for _, status := range []string{"draft", "paused", "blocked", "succeeded", "exhausted", "failed", "stopped"} {
		r := Row{"id": "loop", "status": status}
		Inert("goal_loops", r)
		if r["status"] != status {
			t.Fatal(status)
		}
	}
	r := Row{"id": "swarm", "status": "aborted"}
	Inert("swarms", r)
	if r["status"] != "aborted" {
		t.Fatal(r)
	}
	for _, v := range [][2]string{{"goal_loops", "running"}, {"swarms", "active"}, {"swarm_agents", "active"}} {
		r := Row{"id": "active", "status": v[1]}
		Inert(v[0], r)
		if r["status"] != "paused" {
			t.Fatal(r)
		}
	}
}
func TestSourceCredentialsRemovedByStructureAndDeclaredNames(t *testing.T) {
	ctx := context.Background()
	s := pool(t)
	tx, e := s.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	tables, e := InspectSchema(ctx, tx)
	if e != nil {
		t.Fatal(e)
	}
	mcp := row(`{"id":"mcp","env_json":"{\"NONSTANDARD\":\"env-secret\",\"PUBLIC\":\"keep\"}","headers_json":"{\"X-Custom\":\"header-secret\"}","secret_env_keys":"[\"NONSTANDARD\"]","secret_header_keys":"[\"X-Custom\"]"}`)
	Sanitize("mcp_servers", tables["mcp_servers"], mcp, map[string]bool{})
	raw, _ := orderedjson.Marshal(map[string]any(mcp))
	if strings.Contains(string(raw), "env-secret") || strings.Contains(string(raw), "header-secret") || !strings.Contains(string(raw), "keep") {
		t.Fatal("declared credentials not scrubbed")
	}
	workflow := row(`{"id":"workflow","graph_json":"{\"nodes\":[{\"id\":\"http\",\"params\":{\"headers\":[{\"name\":\"Authorization\",\"value\":\"Bearer workflow-secret\"}],\"prompt\":\"Keep the complete prompt\",\"max_tokens\":120,\"token_budget\":400}}]}"}`)
	Sanitize("workflows", tables["workflows"], workflow, map[string]bool{})
	raw, _ = orderedjson.Marshal(map[string]any(workflow))
	for _, text := range []string{"Keep the complete prompt", "max_tokens", "token_budget"} {
		if !strings.Contains(string(raw), text) {
			t.Fatal("configuration lost", text)
		}
	}
	if strings.Contains(string(raw), "workflow-secret") {
		t.Fatal("header credential escaped")
	}
	config := decode(`{"mongodb":"mongodb://user:uri-secret@a:27017,b:27017/db?api_key=query-secret&replicaSet=r","url":"https://user:web-secret@example.test/path?api_key=query-secret&public=yes","headers":[{"name":"Authorization","value":"Bearer auth-secret"}],"opaque":"keychain:some-ref","$nested":{"$secret":"ref"},"api_auth":{"type":"api_key","key":"X-Custom","value":"apikey-secret"},"custom_headers":[{"name":"X-API-Key","value":"apikey-header-secret"}]}`)
	clean := ScrubJSON(config)
	raw, _ = orderedjson.Marshal(clean)
	for _, secret := range []string{"uri-secret", "web-secret", "query-secret", "auth-secret", "some-ref", "apikey-secret", "apikey-header-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("structured credential escaped")
		}
	}
	if !strings.Contains(string(raw), "public=yes") || !strings.Contains(string(raw), "replicaSet=r") {
		t.Fatal("public configuration lost")
	}
}
func TestSourceExportedRowsFollowPrimaryKeyAndStoredColumns(t *testing.T) {
	ctx := context.Background()
	s := pool(t)
	_, e := s.Writer.Exec("CREATE TABLE archive_fixture(id INTEGER PRIMARY KEY, v BLOB, n REAL, generated TEXT GENERATED ALWAYS AS (id || '-derived') VIRTUAL);INSERT INTO archive_fixture(id,v,n) VALUES(10,x'00ff',1.5),(2,NULL,NULL)")
	if e != nil {
		t.Fatal(e)
	}
	tx, e := s.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	rows, e := ReadRows(ctx, tx, "archive_fixture")
	if e != nil || len(rows) != 2 {
		t.Fatal(e)
	}
	if !reflect.DeepEqual([]any{rows[0]["id"], rows[1]["id"]}, []any{int64(2), int64(10)}) {
		t.Fatal(rows)
	}
	if _, ok := rows[0]["generated"]; ok {
		t.Fatal("generated column exported")
	}
	if rows[0]["v"] != nil {
		t.Fatal("NULL changed")
	}
	raw, _ := json.Marshal(rows[1]["v"])
	if string(raw) != `{"$base64":"AP8="}` {
		t.Fatal(string(raw))
	}
}
func TestArchivePermissionsAndPortableExclusions(t *testing.T) {
	for _, table := range []string{"resource_access_policies", "workspace_members", "user_feature_grants", "auth_sessions", "mcp_allowlist", "vault_notes", "sessions_fts", "mcp_policies"} {
		if !ExcludedTable(table, false) || !ExcludedTable(table, true) {
			t.Fatal(table)
		}
	}
	if ExcludedTable("sessions", false) || !ExcludedTable("sessions", true) || ExcludedTable("mcp_profiles", true) {
		t.Fatal("portable scope changed")
	}
	u := Row{"password_hash": "credential", "disabled": json.Number("0"), "is_root": json.Number("1")}
	Inert("users", u)
	if u["password_hash"] != "" || u["disabled"] != int64(1) || u["is_root"] != int64(0) {
		t.Fatal("identity activated")
	}
}

func TestYAMLSavedKubeconfigRemovesStructuredArbitraryCredentials(t *testing.T) {
	s := pool(t)
	ctx := context.Background()
	tx, e := s.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	tables, e := InspectSchema(ctx, tx)
	if e != nil {
		t.Fatal(e)
	}
	r := Row{"id": "private-kube", "kubeconfig_yaml": "apiVersion: v1\nusers:\n- name: fixture\n  user:\n    token: arbitrary-credential-not-recognized-by-text-redactor\nclusters:\n- name: fixture\n  cluster:\n    server: https://cluster.example.test\n"}
	Sanitize("k8s_clusters", tables["k8s_clusters"], r, map[string]bool{})
	text := r["kubeconfig_yaml"].(string)
	if strings.Contains(text, "arbitrary-credential") || !strings.Contains(text, "https://cluster.example.test") {
		t.Fatal("YAML credential scrub failed")
	}
}

func TestMCPBuiltInMergeAndLocalDefaultPreservation(t *testing.T) {
	s := pool(t)
	ctx := context.Background()
	e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		r := Row{"id": "cloud", "builtin": json.Number("1"), "name": "Cloud", "description": "AWS only here", "all_tools": json.Number("0"), "groups_json": "[\"aws\"]", "include_tools_json": "[]", "exclude_tools_json": "[]", "updated_at": "2026-10-24T00:00:00Z", "is_default": json.Number("1")}
		merged, e := RestoreMCPProfile(ctx, tx, r)
		if e != nil || !merged {
			t.Fatalf("seed preset must merge: %v %v", merged, e)
		}
		var description string
		if e = tx.QueryRowContext(ctx, "SELECT description FROM mcp_profiles WHERE id='cloud'").Scan(&description); e != nil || description != "AWS only here" {
			t.Fatalf("pristine edit not restored: %q %v", description, e)
		}
		if e = RestoreDefaultProfile(ctx, tx, "cloud"); e != nil {
			return e
		}
		var count int
		var current string
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM mcp_profiles WHERE is_default=1").Scan(&count); e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, "SELECT id FROM mcp_profiles WHERE is_default=1").Scan(&current); e != nil {
			return e
		}
		if count != 1 || current != "cloud" {
			t.Fatal(count, current)
		}
		if _, e = tx.ExecContext(ctx, "UPDATE mcp_profiles SET description='local wins',updated_at='locally-edited' WHERE id='cloud'"); e != nil {
			return e
		}
		merged, e = RestoreMCPProfile(ctx, tx, r)
		if e != nil || !merged {
			t.Fatal(e)
		}
		if e = tx.QueryRowContext(ctx, "SELECT description FROM mcp_profiles WHERE id='cloud'").Scan(&description); e != nil || description != "local wins" {
			t.Fatal("local edit overwritten", e)
		}
		if e = RestoreDefaultProfile(ctx, tx, "full"); e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, "SELECT id FROM mcp_profiles WHERE is_default=1").Scan(&current); e != nil || current != "cloud" {
			t.Fatal("local default overwritten", e)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}

func TestSourceStoredSQLiteValuesKeepDynamicKinds(t *testing.T) {
	s := pool(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`CREATE TABLE source_kinds(id INTEGER PRIMARY KEY,flag BOOLEAN,stamp DATETIME,real_value REAL);INSERT INTO source_kinds VALUES(1,1,'2026-01-02 03:04:05.123456789+02:00',1e999)`); e != nil {
		t.Fatal(e)
	}
	rows, e := ReadRows(ctx, s.Reader, "source_kinds")
	if e != nil || len(rows) != 1 {
		t.Fatal(e)
	}
	if rows[0]["flag"] != int64(1) || rows[0]["stamp"] != "2026-01-02 03:04:05.123456789+02:00" || rows[0]["real_value"] != nil {
		t.Fatal("driver conversions changed source dynamic values", rows)
	}
}
func TestSourceInvalidUTF8TextAndInvalidBlobShapesRejected(t *testing.T) {
	s := pool(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`CREATE TABLE bad_text(id INTEGER PRIMARY KEY,v TEXT);INSERT INTO bad_text VALUES(1,CAST(x'ff' AS TEXT))`); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadRows(ctx, s.Reader, "bad_text"); e == nil {
		t.Fatal("source SQLx invalid UTF8 text accepted")
	}
	e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		spec := TableSpec{Columns: []ColumnSpec{{Name: "id", PK: 1}, {Name: "v", Nullable: true}}}
		_, e := InsertRow(ctx, tx, "bad_text", spec, Row{"id": int64(2), "v": map[string]any{"other": "value"}})
		if e == nil || !strings.Contains(e.Error(), "Archive rows must contain scalar database values") {
			t.Fatal(e)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
