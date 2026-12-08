package apiclient

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"reflect"
	"testing"
)

// Original row_to_environment uses from_str::<Vec<String>>().unwrap_or_default():
// one invalid member discards the entire list, null items are not empty names.
// Exercise the actual normal scanner through real SQLite rows, not a mock parser.
func TestScanEnvironmentMatchesSourceDefaultEmptyForInvalidSecretKeyLists(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, raw := range map[string]any{"sql-null": nil, "json-null": `null`, "malformed": `{`, "object": `{}`, "string": `"A"`, "number": `17`, "bool": `true`, "null-member": `[null]`, "mixed-number": `["A",17]`, "mixed-null": `["A",null]`, "mixed-map": `["A",{}]`, "nested-array": `[["A"]]`, "empty": `[]`} {
		t.Run(name, func(t *testing.T) {
			env, e := scanEnvironment(db.QueryRow(`SELECT 'e','w','synthetic','{}',?,1,'2026-01-01T00:00:00Z'`, raw))
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(env.SecretKeys, []string{}) {
				t.Fatalf("source default-empty became partially configured keys: %#v", env.SecretKeys)
			}
			if env.ID != "e" || env.WorkspaceID != "w" || env.Name != "synthetic" || !env.IsActive || env.CreatedAt.Unix() != 1767225600 {
				t.Fatal("normal environment scan changed unrelated fields")
			}
		})
	}
}
func TestScanEnvironmentPreservesSourceValidSecretNamesOrderAndDuplicates(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, tc := range map[string]struct {
		raw  string
		want []string
	}{"empty-name": {`[""]`, []string{""}}, "names": {`["TOKEN","TOKEN",""]`, []string{"TOKEN", "TOKEN", ""}}, "unicode": {`["clé","密钥"]`, []string{"clé", "密钥"}}} {
		t.Run(name, func(t *testing.T) {
			env, e := scanEnvironment(db.QueryRow(`SELECT 'e','w','synthetic','{}',?,1,'2026-01-01T00:00:00Z'`, tc.raw))
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(env.SecretKeys, tc.want) {
				t.Fatalf("valid source keys changed: %#v want %#v", env.SecretKeys, tc.want)
			}
		})
	}
}
